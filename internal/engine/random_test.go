package engine

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/api"
	"github.com/afrase/deshi/internal/connect"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

var seedFlag = flag.Uint64("seed", 0, "play only the random chat with this seed")

// Random chats, each played against the strict server. The seed is in the
// name of a test that fails: go test ./internal/engine -run RandomChats -seed N plays it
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
	sent    map[log.By][]string // the last request to each model over each API, as long as nothing before it may change
	taken   map[log.By][]string // the same of those that got a reply
	running []string            // commands in the background
	offers  []offer             // of the servers
	skills  *notes.SkillsSeen   // nil: nobody has looked
	space   int                 // for the list of skills, in bytes
	turns   int
	images  int
}

// past is a chat as it stood, and the request that would have come next.
type past struct {
	path []log.Record
	next []string
	by   log.By
}

func newPlayer(t *testing.T, seed uint64) *player {
	t.Helper()
	l, first, err := log.Create(t.TempDir(), log.Session{
		Folder: "/src/bakery", System: "You bake.",
		Tools: tools(),
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &player{
		t: t, server: fake.New(), log: l,
		rng:    rand.New(rand.NewPCG(seed, 0)), //nolint:gosec // it has to give the same again
		space:  notes.MaxSkillList,
		before: map[int64]past{}, sent: map[log.By][]string{}, taken: map[log.By][]string{},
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
	case n < 95:
		p.fork()
	case n < 98 && len(p.running) > 0:
		p.add(log.Ended{Call: p.running[0], How: log.HowEnded, Exit: new(1)})
		p.running = p.running[1:]
	default:
		p.reopen()
	}
}

func (p *player) pick() {
	model := fmt.Sprintf("baker-%d", p.rng.IntN(2))
	over := string(connect.Order[p.rng.IntN(3)])
	p.options = log.Options{Connection: "work", API: over, URL: "https://api.example", Model: model}
	p.add(p.options)
}

func (p *player) by() log.By { return log.By{p.options.API, p.options.URL, p.options.Model} }

func (p *player) input() log.Input {
	in := log.Input{ID: fmt.Sprintf("p%d", len(p.records)), Text: p.words(), Files: p.files(), Images: p.pictures()}
	if p.chance(20) {
		in.Notes = []string{view.Note("continue", nil, "Go on.")}
	}
	if p.chance(20) {
		in.Skill = &log.Skill{Name: fmt.Sprintf("loaf%d", p.rng.IntN(5))}
		in.Notes = append(in.Notes, view.Note("skill", [][2]string{{"name", in.Skill.Name}}, p.words()))
	}
	if p.chance(30) {
		p.offers = nil
	}
	for len(p.offers) == 0 || p.chance(30) {
		o := offer{name: fmt.Sprintf("oven%d", p.rng.IntN(4)), about: p.words(), listed: p.chance(80), entry: []string{"", "1c07", "be55"}[p.rng.IntN(3)], kept: p.chance(30)}
		if !slices.ContainsFunc(p.offers, func(other offer) bool { return other.name == o.name }) {
			p.offers = append(p.offers, o)
		}
	}
	p.changeSkills()
	p.tellSkills(&in)
	p.tell(&in)
	return in
}

// tell adds what is new of the servers, and checks that the model then knows
// them as they are.
func (p *player) tell(in *log.Input) {
	p.t.Helper()
	note, told := serversNote(notes.KnownOn(p.records).Servers, p.offers, maxNote)
	if note == "" {
		return
	}
	if in.Told == nil {
		in.Told = &log.Told{}
	}
	in.Notes, in.Told.Servers = append([]string{note}, in.Notes...), told
	known := notes.KnownOn(view.With(p.records, *in)).Servers
	for _, o := range p.offers {
		if state, ok := known[o.name]; !ok || state.Entry != o.entry || o.listed && (!o.kept || state.Tools == "") && state != o.told() {
			p.t.Fatalf("the model knows %+v of %+v", state, o)
		}
		delete(known, o.name)
	}
	if len(known) > 0 {
		p.t.Fatalf("the model still knows %+v", known)
	}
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
	if drop := view.Unseen(p.records); len(drop) > 0 && p.chance(40) {
		return p.withoutPictures(drop)
	}
	p.server.Add(p.answer())
	request := p.add(log.Request{Bytes: 1, For: log.ForTurn}).N
	reply, err := p.send(p.build(p.records))
	if err == nil {
		return p.reply(request, reply)
	}
	if isBroken(err) && p.chance(50) { // the user pressed Stop just then
		if reply.Text != "" {
			p.add(log.Reply{Request: request, By: p.by(), Cut: true, Text: reply.Text})
			p.taken[p.by()] = p.sent[p.by()]
		}
		return log.EndStopped
	}
	p.add(log.Void{Request: request, Error: log.Error{Kind: "broken"}})
	if p.chance(30) {
		return log.EndFailed
	}
	return ""
}

func isBroken(err error) bool {
	e, ok := errors.AsType[*api.Error](err)
	return ok && e.Kind == api.Broken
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
			parts = append(parts, p.call())
		}
	}
	return parts // may be empty, as real ones are at times
}

func (p *player) call() fake.Part {
	switch n := p.rng.IntN(100); {
	case n < 60:
		return fake.Command{Command: "echo " + p.words()}
	case n < 90:
		return fake.Call{Tool: "mcp", Arguments: fmt.Sprintf(`{"server": "oven", "arguments": {"z": %d.0, "a": "<☘>"}}`, p.rng.IntN(1000))}
	case n < 95:
		return fake.Call{Tool: "mcp", Arguments: `["oven"]`}
	default:
		return fake.Call{Tool: "show", Arguments: `{"command":"ls"}`}
	}
}

// send checks a request against the last one to the same model.
func (p *player) send(req view.Request) (log.Reply, error) {
	p.t.Helper()
	now := pieces(p.t, p.options.API, req)
	if last := p.sent[p.by()]; !goesOn(last, now) {
		p.t.Fatalf("a request changed what was sent before:\n%q\n%q", last, now)
	}
	p.sent[p.by()] = now
	reply, err := call(p.t, p.server, p.by(), req)
	if err == nil {
		p.taken[p.by()] = now
	}
	return reply, err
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
	for i, c := range r.Calls {
		c.Call = fmt.Sprintf("c%d", calls+i+1)
		r.Calls[i] = meant(c)
	}
	p.add(r)
	stopped := false
	for _, c := range r.Calls {
		if stopped || useless(c, p.records[0].Body.(log.Session).Offered()) != "" || r.Stop == log.StopRefusal {
			p.add(log.Result{Call: c.Call, How: log.HowNotRun, Text: "[not run]"})
			continue
		}
		stopped = p.chance(10)
		if c.Tool != "" {
			p.serve(c)
		} else {
			p.command(c, stopped)
		}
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

// serve does what a call to a tool server leaves in the log. A mere look at
// what there is asks no server, but may be long enough for a file.
func (p *player) serve(c log.Call) {
	r := log.Result{Call: c.Call, How: log.HowEnded, Bytes: 4, Text: p.words() + "[done]"}
	out := "out/" + c.Call + ".txt"
	if p.chance(30) {
		r.Out = out
	} else {
		p.add(log.Command{Call: c.Call, Server: "oven", Tool: "bake", Start: time.Now(), Out: out})
		r.Images, r.Failed = p.pictures(), p.chance(20)
	}
	p.add(r)
}

func (p *player) compact() {
	p.add(log.Compact{
		By: log.CompactByUser, How: log.CompactModel, Text: view.Note("summary", nil, p.words()),
		Files: p.files(), Images: p.pictures(),
	})
	p.changed()
}

// changed says that what was sent before may be another now.
func (p *player) changed() {
	clear(p.sent)
	clear(p.taken)
}

// withoutPictures leaves out what a server didn't take. What got a reply before
// stays as it was, with all its thinking.
func (p *player) withoutPictures(drop []log.Drop) string {
	request := p.add(log.Request{Bytes: 1, For: log.ForTurn}).N
	p.add(log.Void{Request: request, Error: log.Error{Kind: "refused", Status: 400}})
	body := log.Shrink{New: true, Why: "400", Drop: drop, Before: 2, After: 1}
	request = p.add(log.Request{Bytes: 1, For: log.ForTurn}).N
	p.sent = maps.Clone(p.taken)
	p.server.Add(fake.Reply{fake.Thinking(p.words()), fake.Text(p.words())})
	reply, err := p.send(p.build(view.With(p.records, body)))
	if err != nil {
		p.t.Fatal(err)
	}
	p.add(body)
	if left := view.Unseen(p.records); left != nil {
		p.t.Fatalf("these pictures are left: %+v", left)
	}
	return p.reply(request, reply)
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
			dropImages(r.N, b.Images)
			if p.chance(50) {
				drop = append(drop, log.Drop{N: r.N, Text: "[an output was here]"})
			}
		default:
		}
	}
	if p.chance(50) {
		drop, _ = view.Halve(p.records, p.chance(30))
	}
	body := log.Shrink{Why: "413", Drop: drop, Before: 2, After: 1}
	request := p.add(log.Request{Bytes: 1, For: log.ForTurn}).N
	trial := append(slices.Clip(p.records), log.Record{N: request + 1, Body: body})
	req := p.build(trial)
	if p.chance(30) {
		p.server.Add(fake.HTTPError{Status: 413, Body: "too big"})
		if _, err := call(p.t, p.server, p.by(), req); err == nil {
			p.t.Fatal("a refused request got a reply")
		}
		p.add(log.Void{Request: request, Error: log.Error{Kind: "too big", Status: 413}})
		return "" // nothing has changed: the next request is checked against the last
	}
	p.server.Add(fake.Reply{fake.Thinking(p.words()), fake.Text(p.words()), fake.Command{Command: "ls"}})
	p.changed()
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
	return pieces(p.t, p.options.API, p.build(append(slices.Clip(records),
		log.Record{N: n + 1, Body: p.options}, log.Record{N: n + 2, Body: log.Input{Text: "And now?"}})))
}

// point gives any place on the path where no command waits.
func (p *player) point() int {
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
	return points[p.rng.IntN(len(points))]
}

func (p *player) rewind() {
	i := p.point()
	to := p.path[i].N
	p.goBack(log.Rewind{To: to}, p.path[:i+1])
	if got, want := p.upcoming(p.records), p.upcoming(p.records[:to]); !slices.Equal(got, want) {
		p.t.Fatalf("after a rewind to %d\ngot  %q\nwant %q", to, got, want)
	}
}

// fork copies the chat up to any point. What was asked there next is asked in
// the copy with the same bytes.
func (p *player) fork() {
	p.t.Helper()
	to := p.path[p.point()].N
	first, _ := p.records[0].Body.(log.Session)
	first.From, first.First = &log.From{ID: first.ID, At: to}, &log.First{ID: first.ID, Folder: first.Folder}
	dir, err := log.Fork(p.t.Context(), p.log.Dir(), to, first, p.options)
	if err != nil {
		p.t.Fatal(err)
	}
	l, records, err := log.Open(dir)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		p.t.Fatal(err)
	}
	if got, want := p.upcoming(records), p.upcoming(p.records[:to]); !slices.Equal(got, want) {
		p.t.Fatalf("in a fork at %d\ngot  %q\nwant %q", to, got, want)
	}
	if b := openBooks(records); !b.closed() {
		p.t.Fatalf("in a fork at %d these are open: %+v", to, b)
	}
}

func (p *player) goBack(r log.Rewind, path []log.Record) {
	was := past{p.path, p.upcoming(p.records), p.by()}
	p.path = path
	p.before[p.add(r).N] = was
	p.changed()
}

// undo takes back the last rewind that counts.
func (p *player) undo() {
	for _, r := range slices.Backward(p.path) {
		if _, ok := r.Body.(log.Rewind); !ok {
			continue
		}
		was := p.before[r.N]
		p.goBack(log.Rewind{To: r.N - 1, Undo: true}, was.path)
		if got := p.upcoming(p.records); was.by == p.by() && !slices.Equal(got, was.next) {
			p.t.Fatalf("after the undo of %d\ngot  %q\nwant %q", r.N, got, was.next)
		}
		return
	}
}
