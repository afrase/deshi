package engine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
)

const publicList = `{
	"mill": {"npm": "mill-client", "models": {
		"loaf": {"reasoning": true, "reasoning_options": [{"type": "effort", "values": ["low", "high"]}], "limit": {"context": 90000, "output": 8000}}
	}},
	"meadow": {"models": {"mill/loaf": {"canonical_model_id": "mill/loaf"}}}
}`

// library serves the public list.
type library struct {
	url   string
	text  string // that it has
	asked atomic.Int64
	// waits holds up each answer until it is closed; nil: it doesn't.
	waits atomic.Pointer[chan struct{}]
}

func newLibrary(t *testing.T) *library {
	t.Helper()
	l := &library{text: publicList}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.asked.Add(1)
		if waits := l.waits.Load(); waits != nil {
			select {
			case <-*waits:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = io.WriteString(w, l.text)
	}))
	t.Cleanup(web.Close)
	l.url = web.URL
	return l
}

func (l *library) hold() chan struct{} {
	waits := make(chan struct{})
	l.waits.Store(&waits)
	return waits
}

func (l *library) use(c *Config) { c.Catalog = l.url }

// fetched waits until no request for the public list runs.
func (b *bakery) fetched() {
	b.fetching.mu.Lock()
	done := b.fetching.done
	b.fetching.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (b *bakery) forgets() {
	b.t.Helper()
	b.fetched()
	files, err := filepath.Glob(filepath.Join(b.config.Home, "catalog-*.json"))
	b.must(err)
	for _, file := range files {
		b.must(os.Remove(file))
	}
}

// A server that has only names is asked over the right API with its first message,
// and a menu has the efforts and the size.
func TestWhatThePublicListAdds(t *testing.T) {
	list := newLibrary(t)
	b := newBakery(t, list.use, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Sliced.")})
	b.over("")
	b.silent(fake.Model{Efforts: []string{"low", "high"}, Adaptive: true})
	b.fetched()
	m := b.loaf()
	if m.API != APIChat || m.APIFrom != FromCatalog || !slices.Equal(m.Efforts, []string{"low", "high"}) || m.EffortsFrom != FromCatalog ||
		m.Limits != (Limits{Window: 90_000, Output: 8000}) || m.LimitsFrom != FromCatalog {
		t.Errorf("it is %+v", m)
	}
	before := list.asked.Load()
	chat := b.createSilent("high")
	chat.asks("Bake")
	b.must(chat.SetOptions(t.Context(), Options{Connection: "work", Model: "loaf", Effort: "low"}))
	chat.asks("Slice")
	if got := b.asked() + " " + b.efforts(); got != "CC high|low" {
		t.Errorf("it was asked over %s", got)
	}
	if n := list.asked.Load(); before != 1 || n != before {
		t.Errorf("the list was fetched %d times, and %d with the turns", before, n)
	}
}

// The list may be wrong for this server. Then what the server says counts.
func TestARefusalOfWhatThePublicListSays(t *testing.T) {
	list := newLibrary(t)
	b := newBakery(t, list.use, fake.Reply{fake.Text("Baked.")})
	b.over("")
	b.silent(fake.Model{Efforts: []string{"low"}, APIs: []string{"responses"}})
	b.fetched()
	chat := b.createSilent("high")
	chat.say("Bake")
	if end := chat.ends(1); end.How != "done" {
		t.Fatalf("it ended as %+v, %v", end, end.Error)
	}
	if got := b.asked() + " " + b.efforts(); got != "CRR high|high|low" {
		t.Errorf("it was asked over %s", got)
	}
	if m := b.loaf(); m.API != APIResponses || m.APIFrom != FromRefusal || slices.Contains(m.Efforts, "high") {
		t.Errorf("then it is %+v", m)
	}
}

// Its sizes may be those of another server's larger window. Then the chat goes on with
// a shorter reply, and nothing is taken out of it.
func TestThePublicListNamesTooLongAReply(t *testing.T) {
	list := newLibrary(t)
	list.text = strings.NewReplacer("90000", "1000000", "8000", "128000", "mill-client", "@ai-sdk/anthropic").Replace(publicList)
	together := badRequest("input length and `max_tokens` exceed context limit: 80000 + 128000 > 200000, decrease input length or `max_tokens`")
	b := newBakery(t, list.use, together, fake.Reply{fake.Text("Baked.")}, fake.Reply{fake.Text("Sliced.")})
	b.over("")
	b.silent(fake.Model{Adaptive: true})
	b.fetched()
	chat := b.createSilent("")
	chat.say("Bake")
	if end := chat.ends(1); end.How != "done" {
		t.Fatalf("it ended as %+v, %v", end, end.Error)
	}
	chat.asks("Slice")
	if got := b.asked() + " " + b.longest(); got != "MMM 128000 32000 32000" {
		t.Errorf("the requests were %s", got)
	}
	if n := count[Shrunk](chat.closeAndCompare(), nil); n != 0 {
		t.Error("the chat was made shorter")
	}
}

// Without an address nothing is fetched, and a copy that is there isn't used.
func TestNoPublicList(t *testing.T) {
	list := newLibrary(t)
	with := newBakery(t, list.use)
	with.fetched()
	var strange atomic.Int64
	b := newBakery(t, func(c *Config) {
		c.Home = with.config.Home
		c.HTTP = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(list.url, "http://"+r.URL.Host) {
				strange.Add(1)
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
	})
	b.over("")
	b.silent(fake.Model{})
	if m := b.loaf(); m.API != APIResponses || m.APIFrom != FromNobody || m.Efforts != nil || m.EffortsFrom != FromNobody || m.LimitsFrom != FromNobody {
		t.Errorf("it is %+v", m)
	}
	if n := strange.Load(); n != 0 {
		t.Errorf("it was fetched %d times", n)
	}
}

func TestManyRefreshesFetchOnce(t *testing.T) {
	list := newLibrary(t)
	b := newBakery(t, list.use)
	b.forgets()
	waits, before, seen := list.hold(), list.asked.Load(), len(b.server.Requests())
	b.time.stop()
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if _, err := b.Refresh(t.Context(), "work"); err != nil {
				t.Error(err)
			}
		})
	}
	// The public list is asked for before the server is.
	for end := time.Now().Add(20 * time.Second); len(b.server.Requests()) < seen+8; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not all of them have asked the server")
		}
	}
	if _, err := b.Models("work"); err != nil {
		t.Error(err)
	}
	close(waits)
	all.Wait()
	if n := list.asked.Load() - before; n != 1 {
		t.Errorf("it was fetched %d times", n)
	}
	b.time.run()
}

// refreshes is a Refresh that nothing may hold up, on a clock that stands.
func (b *bakery) refreshes() {
	b.t.Helper()
	b.time.stop()
	defer b.time.run()
	ctx, cancel := context.WithTimeout(b.t.Context(), 5*time.Second)
	defer cancel()
	_, err := b.Refresh(ctx, "work")
	b.must(err)
	b.must(ctx.Err())
}

// All together wait for one request no longer than one would, and nobody does if there
// is an old copy.
func TestNobodyWaitsForThePublicListAgain(t *testing.T) {
	list := newLibrary(t)
	b := newBakery(t, list.use)
	b.forgets()
	list.hold()
	if _, err := b.Refresh(t.Context(), "work"); err != nil { // its wait is over at once
		t.Fatal(err)
	}
	b.refreshes()

	list.waits.Store(nil)
	b = newBakery(t, list.use)
	b.must(b.WaitForCatalog(t.Context()))
	files, err := filepath.Glob(filepath.Join(b.config.Home, "catalog-*.json"))
	b.must(err)
	data, err := os.ReadFile(files[0])
	b.must(err)
	b.must(os.WriteFile(files[0], regexp.MustCompile(`"asked":"\d+`).ReplaceAll(data, []byte(`"asked":"2020`)), 0o600))
	waits, before := list.hold(), list.asked.Load()
	b.refreshes()
	close(waits)
	b.must(b.WaitForCatalog(t.Context()))
	if n := list.asked.Load() - before; n != 1 {
		t.Errorf("the old one was asked for again %d times", n)
	}
}

// If it fails nobody tries again for a while.
func TestAPublicListThatFails(t *testing.T) {
	list := newLibrary(t)
	list.text = "<html>"
	b := newBakery(t, list.use)
	for range 3 {
		if _, err := b.Refresh(t.Context(), "work"); err != nil {
			t.Error(err)
		}
		if err := b.WaitForCatalog(t.Context()); err == nil {
			t.Error("nobody is told that it failed")
		}
	}
	if n := list.asked.Load(); n != 1 {
		t.Errorf("it was asked for %d times", n)
	}
	b.fetching.failed = b.fetching.failed.Add(-catalogPause)
	b.refreshes()
	b.fetched()
	if n := list.asked.Load(); n != 2 {
		t.Errorf("later it was asked for %d times", n)
	}
}

// The server's list is there and the public one takes its time. Refresh doesn't
// wait for long, and a later look has all of it.
func TestAPublicListThatIsLate(t *testing.T) {
	list := newLibrary(t)
	b := newBakery(t, list.use)
	b.forgets()
	waits := list.hold()
	b.over("")
	b.silent(fake.Model{})
	if m := b.loaf(); m.Efforts != nil {
		t.Errorf("before it came the model is %+v", m)
	}
	close(waits)
	b.fetched()
	if m := b.loaf(); m.EffortsFrom != FromCatalog || m.APIFrom != FromCatalog {
		t.Errorf("then it is %+v", m)
	}
}

// A chat may have been made before it came. If nothing was answered yet it goes to the
// API that the list has. If something was it stays, but the size of the window is news
// for it too.
func TestAChatIsOlderThanThePublicList(t *testing.T) {
	list := newLibrary(t)
	b := newBakery(t, list.use, slices.Repeat([]fake.Step{fake.Reply{fake.Text("Yes.")}}, 5)...)
	b.forgets()
	waits := list.hold()
	b.over("")
	b.silent(fake.Model{})
	begun, fresh, picked := b.createSilent(""), b.createSilent(""), b.createSilent("")
	begun.asks("Bake")
	close(waits)
	b.fetched()
	begun.asks("Slice")
	fresh.asks("Bake")
	b.must(picked.SetOptions(t.Context(), picked.Options()))
	picked.asks("Bake")
	begun.asks("Eat")
	if got := b.asked(); got != "RRCCR" {
		t.Errorf("they were asked over %s", got)
	}
	for name, c := range map[string]*chat{"begun": begun, "fresh": fresh, "picked": picked} {
		var told []OptionsChanged
		for _, e := range c.closeAndCompare() {
			if o, ok := e.Body.(OptionsChanged); ok {
				told = append(told, o)
			}
		}
		if len(told) != 2 || told[1].Limits != (Limits{Window: 90_000, Output: 8000}) || told[1].Moved != "" {
			t.Errorf("%s: it says %+v", name, told)
		}
	}
}

// Nor does it matter that nobody answers there, or that the program ends meanwhile.
func TestAPublicListThatNeverComes(t *testing.T) {
	b := newBakery(t, func(c *Config) { c.Catalog = "http://127.0.0.1:1/api.json" })
	b.fetched()
	if m, err := b.Models("work"); err != nil || len(m) != 2 {
		t.Errorf("got %+v, %v", m, err)
	}

	list := newLibrary(t)
	list.hold()
	b = newBakery(t, list.use)
	b.must(b.Close(t.Context()))
	if _, err := b.Refresh(t.Context(), "work"); err != nil {
		t.Error(err)
	}
	if n := list.asked.Load(); n > 1 || b.fetching.done != nil {
		t.Errorf("after the end it was fetched, %d times in all", n)
	}
}

// It comes for a connection that was there before, without a word to its server, and
// can be turned off and on.
func TestThePublicListByItself(t *testing.T) {
	list := newLibrary(t)
	var off atomic.Bool
	b := newBakery(t, func(c *Config) {
		list.use(c)
		c.UseCatalog = func() bool { return !off.Load() }
	})
	b.over("")
	b.silent(fake.Model{})
	b.forgets()
	fetched, seen := list.asked.Load(), len(b.server.Requests())
	off.Store(true)
	b.must(b.RefreshCatalog(t.Context()))
	if n := list.asked.Load() - fetched; n != 0 {
		t.Errorf("it was fetched %d times while it is off", n)
	}
	off.Store(false)
	b.must(b.RefreshCatalog(t.Context()))
	b.must(b.RefreshCatalog(t.Context()))
	if n, m := list.asked.Load()-fetched, len(b.server.Requests())-seen; n != 1 || m != 0 {
		t.Errorf("it was fetched %d times, with %d requests to the server", n, m)
	}
	if m := b.loaf(); m.EffortsFrom != FromCatalog {
		t.Errorf("it is %+v", m)
	}
	off.Store(true)
	if m := b.loaf(); m.EffortsFrom != FromNobody {
		t.Errorf("turned off it is %+v", m)
	}
}
