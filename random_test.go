package deshi

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

var seedFlag = flag.Uint64("seed", 0, "play only the random chat with this seed")

// Random chats, each played against the strict server. The seed is in the
// name of a test that fails: go test -run RandomChats -seed N plays it
// again.
func TestRandomChats(t *testing.T) {
	seeds := []uint64{*seedFlag}
	if *seedFlag == 0 {
		start := uint64(time.Now().UnixNano())
		t.Logf("the first seed is %d", start)
		seeds = nil
		for i := range uint64(5) {
			seeds = append(seeds, start+i)
		}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			p := newPlayer(t, seed)
			for range 35 {
				p.act()
				p.check()
			}
			p.reopen()
			p.cut()
		})
	}
}

// player plays a chat. Beside the log it keeps what it expects of it.
type player struct {
	t       *testing.T
	rng     *rand.Rand
	server  *fake.Server
	log     *log.Log
	records []log.Record
	live    []Event // as they came

	path    []log.Record   // what should count now
	before  map[int64]past // how it was before each rewind
	options log.Options
	sent    map[string][]string // the last request to each model, as long as nothing before it may change
	running []string            // commands in the background
	turns   int
	images  int
}

// past is a chat as it stood, and the request that would have come next.
type past struct {
	path  []log.Record
	next  []string
	model string
}

func newPlayer(t *testing.T, seed uint64) *player {
	t.Helper()
	l, first, err := log.Create(t.TempDir(), log.Session{
		Folder: "/src/bakery", System: "You bake.",
		Tool: log.Tool{Name: "bash", Schema: []byte(`{"type":"object"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &player{
		t: t, server: fake.New(), log: l,
		rng:    rand.New(rand.NewPCG(seed, 0)), //nolint:gosec // it has to give the same again
		before: map[int64]past{}, sent: map[string][]string{},
	}
	t.Cleanup(func() {
		if err := p.log.Close(); err != nil {
			t.Error(err)
		}
	})
	p.took(first)
	p.pick()
	return p
}

func (p *player) took(r log.Record) {
	p.records = append(p.records, r)
	p.path = append(slices.Clip(p.path), r)
	if e, ok := eventOf(r); ok {
		p.live = append(p.live, e)
	}
}

func (p *player) add(b log.Body) log.Record {
	p.t.Helper()
	r, err := p.log.Append(b)
	if err != nil {
		p.t.Fatal(err)
	}
	p.took(r)
	return r
}

func (p *player) chance(percent int) bool { return p.rng.IntN(100) < percent }

func (p *player) words() string {
	return fmt.Sprintf("%s <%d> & \"rye\"\n", []string{"Bake", "Slice", "Water", "Plant ☘"}[p.rng.IntN(4)], p.rng.IntN(1000))
}

// act does one thing in a quiet chat.
func (p *player) act() {
	switch n := p.rng.IntN(100); {
	case n < 55:
		p.turn()
	case n < 75:
		p.rewind()
	case n < 83:
		p.undo()
	case n < 88:
		p.compact()
	case n < 93:
		p.pick()
	case n < 97 && len(p.running) > 0:
		p.add(log.Ended{Call: p.running[0], How: log.HowEnded, Exit: new(1)})
		p.running = p.running[1:]
	default:
		p.reopen()
	}
}

func (p *player) pick() {
	model := fmt.Sprintf("baker-%d", p.rng.IntN(2))
	p.options = log.Options{Connection: "work", API: "messages", URL: "https://api.example", Model: model}
	p.add(p.options)
}

func (p *player) by() log.By { return log.By{p.options.API, p.options.URL, p.options.Model} }

func (p *player) input() log.Input {
	in := log.Input{ID: fmt.Sprintf("p%d", len(p.records)), Text: p.words(), Files: p.files(), Images: p.pictures()}
	if p.chance(20) {
		in.Notes = []string{view.Note("continue", nil, "Go on.")}
	}
	return in
}

func (p *player) files() []log.File {
	if p.chance(80) {
		return nil
	}
	return []log.File{{Path: "/src/bakery/AGENTS.md", Text: p.words() + "</note>"}}
}

func (p *player) pictures() []log.Image {
	var images []log.Image
	for p.chance(30) {
		p.images++
		images = append(images, log.Image{File: fmt.Sprintf("img/%d.png", p.images), Type: "image/png", Bytes: 10})
	}
	return images
}

func (p *player) turn() {
	p.turns++
	p.add(log.Turn{Turn: p.turns})
	p.add(p.input())
	how := ""
	for how == "" {
		how = p.step()
	}
	p.add(log.End{Turn: p.turns, How: how})
}

// step sends a request and does what the reply asks for. It says how the
// turn ended, or "".
func (p *player) step() string {
	if p.chance(8) {
		p.compact()
	}
	if p.chance(12) {
		return p.shrink()
	}
	p.server.Add(p.answer())
	request := p.add(log.Request{Bytes: 1, For: log.ForTurn}).N
	reply, err := p.send(p.build(p.records))
	if err == nil {
		return p.reply(request, reply)
	}
	if errors.Is(err, errBroken) && p.chance(50) { // the user pressed Stop just then
		if reply.Text != "" {
			p.add(log.Reply{Request: request, By: p.by(), Cut: true, Text: reply.Text})
		}
		return log.EndStopped
	}
	p.add(log.Void{Request: request, Error: log.Error{Kind: "broken"}})
	if p.chance(30) {
		return log.EndFailed
	}
	return ""
}

// answer makes the server's next step.
func (p *player) answer() fake.Step {
	var parts fake.Reply
	if p.chance(70) {
		parts = append(parts, fake.Thinking(p.words()))
	}
	if p.chance(70) {
		parts = append(parts, fake.Text(p.words()))
	}
	switch n := p.rng.IntN(100); {
	case n < 6:
		return fake.HTTPError{Status: 529, Body: "busy"}
	case n < 14:
		return append(parts, fake.Text("Half a loaf"), fake.Break{})
	case n < 18:
		return append(parts, fake.Command{Command: "never run"}, fake.Refusal)
	case n < 24:
		return append(parts, fake.Arguments(`{"command": "cat > a`), fake.Length)
	case n < 65:
		for range 1 + p.rng.IntN(3) {
			if p.chance(30) {
				parts = append(parts, fake.Thinking(p.words()))
			}
			parts = append(parts, fake.Command{Command: "echo " + p.words()})
		}
	}
	return parts // may be empty, as real ones are at times
}

// send checks a request against the last one to the same model.
func (p *player) send(req view.Request) (log.Reply, error) {
	p.t.Helper()
	now := pieces(req)
	if last := p.sent[p.options.Model]; len(last) > len(now) || !slices.Equal(last, now[:len(last)]) {
		p.t.Fatalf("a request changed what was sent before:\n%q\n%q", last, now)
	}
	p.sent[p.options.Model] = now
	return call(p.t, p.server, p.options.Model, req)
}

func (p *player) build(records []log.Record) view.Request {
	p.t.Helper()
	req, err := view.Build(records)
	if err != nil {
		p.t.Fatal(err)
	}
	return req
}

func (p *player) reply(request int64, r log.Reply) string {
	r.Request, r.By = request, p.by()
	calls := p.log.Calls()
	for i := range r.Calls {
		r.Calls[i].Call = fmt.Sprintf("c%d", calls+i+1)
	}
	p.add(r)
	stopped := false
	for _, c := range r.Calls {
		if stopped || c.Bad != "" || r.Stop == log.StopRefusal {
			p.add(log.Result{Call: c.Call, How: log.HowNotRun, Text: "[not run]"})
			continue
		}
		stopped = p.chance(10)
		p.command(c, stopped)
	}
	switch {
	case r.Stop == log.StopRefusal:
		return log.EndRefused
	case stopped:
		return log.EndStopped
	case len(r.Calls) == 0:
		return log.EndDone
	}
	if p.chance(15) {
		in := p.input()
		in.Steered = true
		p.add(in)
	}
	return ""
}

func (p *player) command(c log.Call, stopped bool) {
	out := "out/" + c.Call + ".txt"
	p.add(log.Command{Call: c.Call, Command: c.Command, PID: 1 + p.rng.IntN(9999), Start: time.Now(), Out: out})
	r := log.Result{Call: c.Call, How: log.HowEnded, Exit: new(0), Bytes: 4, Text: p.words() + "[exit 0]"}
	switch {
	case stopped:
		r.How, r.Exit = log.HowStopped, nil
	case p.chance(20):
		r.How, r.Exit = log.HowRunning, nil
	case p.chance(10):
		r.Left = true
	}
	if r.How == log.HowRunning || r.Left {
		p.running = append(p.running, c.Call)
	}
	p.add(r)
}

func (p *player) compact() {
	p.add(log.Compact{
		By: log.CompactByUser, How: log.CompactModel, Text: view.Note("summary", nil, p.words()),
		Files: p.files(), Images: p.pictures(),
	})
	clear(p.sent)
}

// shrink tries a smaller request. It is logged only if it got a reply.
func (p *player) shrink() string {
	var drop []log.Drop
	dropImages := func(n int64, images []log.Image) {
		for i := range images {
			if p.chance(50) {
				drop = append(drop, log.Drop{N: n, Image: &i, Text: "[an image was here]"})
			}
		}
	}
	for _, r := range p.path {
		switch b := r.Body.(type) {
		case log.Input:
			dropImages(r.N, b.Images)
		case log.Compact:
			dropImages(r.N, b.Images)
		case log.Result:
			if p.chance(50) {
				drop = append(drop, log.Drop{N: r.N, Text: "[an output was here]"})
			}
		default:
		}
	}
	body := log.Shrink{Why: "413", Drop: drop, Before: 2, After: 1}
	request := p.add(log.Request{Bytes: 1, For: log.ForTurn}).N
	trial := append(slices.Clip(p.records), log.Record{N: request + 1, Body: body})
	req := p.build(trial)
	if p.chance(30) {
		p.server.Add(fake.HTTPError{Status: 413, Body: "too big"})
		if _, err := call(p.t, p.server, p.options.Model, req); err == nil {
			p.t.Fatal("a refused request got a reply")
		}
		p.add(log.Void{Request: request, Error: log.Error{Kind: "too big", Status: 413}})
		return "" // nothing has changed: the next request is checked against the last
	}
	p.server.Add(fake.Reply{fake.Thinking(p.words()), fake.Text(p.words()), fake.Command{Command: "ls"}})
	clear(p.sent)
	reply, err := p.send(req)
	if err != nil {
		p.t.Fatal(err)
	}
	p.add(body)
	return p.reply(request, reply)
}

// upcoming gives the request that would follow if the user wrote now.
func (p *player) upcoming(records []log.Record) []string {
	p.t.Helper()
	n := int64(len(records))
	return pieces(p.build(append(slices.Clip(records),
		log.Record{N: n + 1, Body: p.options}, log.Record{N: n + 2, Body: log.Input{Text: "And now?"}})))
}

// rewind goes back to any point of the path where no command waits.
func (p *player) rewind() {
	var points []int
	open := 0
	for i, r := range p.path {
		switch b := r.Body.(type) {
		case log.Reply:
			open += len(b.Calls)
		case log.Result:
			open--
		default:
		}
		if open == 0 && i > 0 {
			points = append(points, i)
		}
	}
	i := points[p.rng.IntN(len(points))]
	to := p.path[i].N
	p.goBack(log.Rewind{To: to}, p.path[:i+1])
	if got, want := p.upcoming(p.records), p.upcoming(p.records[:to]); !slices.Equal(got, want) {
		p.t.Fatalf("after a rewind to %d\ngot  %q\nwant %q", to, got, want)
	}
}

func (p *player) goBack(r log.Rewind, path []log.Record) {
	was := past{p.path, p.upcoming(p.records), p.options.Model}
	p.path = path
	p.before[p.add(r).N] = was
	clear(p.sent)
}

// undo takes back the last rewind that counts.
func (p *player) undo() {
	for _, r := range slices.Backward(p.path) {
		if _, ok := r.Body.(log.Rewind); !ok {
			continue
		}
		was := p.before[r.N]
		p.goBack(log.Rewind{To: r.N - 1, Undo: true}, was.path)
		if got := p.upcoming(p.records); was.model == p.options.Model && !slices.Equal(got, was.next) {
			p.t.Fatalf("after the undo of %d\ngot  %q\nwant %q", r.N, got, was.next)
		}
		return
	}
}

// check looks at the path and at what a screen would show.
func (p *player) check() {
	p.t.Helper()
	if got := view.Path(p.records); !reflect.DeepEqual(got, p.path) {
		p.t.Fatalf("the path is\n%+v\nwant\n%+v", got, p.path)
	}
	started, shown := map[string]int{}, map[int64]bool{}
	var options OptionsChanged
	for _, e := range history(p.records) {
		if shown[e.N] {
			p.t.Fatalf("event %d is shown twice", e.N)
		}
		shown[e.N] = true
		switch b := e.Body.(type) {
		case OptionsChanged:
			options = b
		case CommandStarted:
			started[b.Call]++
		case CommandEnded:
			if started[b.Call] == 0 {
				p.t.Fatalf("%s ended without a start", b.Call)
			}
		default:
		}
	}
	if options.Model != p.options.Model {
		p.t.Fatalf("the history says %q is picked, not %q", options.Model, p.options.Model)
	}
	for _, c := range p.running {
		if started[c] != 1 {
			p.t.Fatalf("%s runs and is shown %d times", c, started[c])
		}
	}
	for _, r := range p.path {
		if e, ok := r.Body.(log.Ended); !shown[r.N] && (!ok || started[e.Call] > 0) {
			p.t.Fatalf("record %d counts and isn't shown", r.N)
		}
	}
}

// reopen reads the chat back.
func (p *player) reopen() {
	p.t.Helper()
	if err := p.log.Close(); err != nil {
		p.t.Fatal(err)
	}
	l, records, err := log.Open(p.log.Dir())
	if err != nil {
		p.t.Fatal(err)
	}
	if l.ReadOnly() != nil || !reflect.DeepEqual(records, p.records) {
		p.t.Fatalf("read back, the chat differs (%v)\ngot  %+v\nwant %+v", l.ReadOnly(), records, p.records)
	}
	if got := eventsOf(records); !reflect.DeepEqual(got, p.live) {
		p.t.Fatalf("replayed\n%+v\nlive\n%+v", got, p.live)
	}
	p.log = l
}

// cut opens the chat as crashes at many places would leave it.
func (p *player) cut() {
	const name = "log.jsonl"
	data, err := os.ReadFile(filepath.Join(p.log.Dir(), name))
	if err != nil {
		p.t.Fatal(err)
	}
	dir := p.t.TempDir()
	for range 50 {
		size := p.rng.IntN(len(data) + 1)
		if err := os.WriteFile(filepath.Join(dir, name), data[:size], 0o600); err != nil {
			p.t.Fatal(err)
		}
		l, records, err := log.Open(dir)
		if err != nil {
			p.t.Fatalf("cut at %d: %v", size, err)
		}
		if n := bytes.Count(data[:size], []byte("\n")); len(records) != n || n > 0 && !reflect.DeepEqual(records, p.records[:n]) {
			p.t.Fatalf("cut at %d: got %+v", size, records)
		}
		if err := errors.Join(l.Repair(), l.Close()); err != nil {
			p.t.Fatalf("cut at %d: %v", size, err)
		}
	}
}
