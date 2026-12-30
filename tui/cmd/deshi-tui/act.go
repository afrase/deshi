package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/afrase/deshi"
)

// stream has the events of a chat as they come.
type stream struct {
	events chan deshi.Event
	err    error // why it ended, there once events is closed
	stop   context.CancelFunc
}

type (
	happened struct {
		stream *stream
		events []deshi.Event
	}
	// broken says that no more events come.
	broken struct {
		stream *stream
		err    error
	}
)

// follow gives the events from number n on.
func follow(ctx context.Context, chat *deshi.Session, n int64) *stream {
	ctx, stop := context.WithCancel(ctx)
	s := &stream{events: make(chan deshi.Event, 64), stop: stop}
	go func() {
		defer stop()
		defer close(s.events)
		for e, err := range chat.Events(ctx, n) {
			if err != nil {
				s.err = err
				return
			}
			select {
			case s.events <- e:
			case <-ctx.Done():
				s.err = ctx.Err()
				return
			}
		}
	}()
	return s
}

// next waits for an event and gives it with those that are there already, so that a
// fast reply doesn't draw the screen for each piece.
func (s *stream) next() tea.Msg {
	e, ok := <-s.events
	if !ok {
		if s.err == nil || errors.Is(s.err, context.Canceled) {
			return nil // it was closed or left on purpose
		}
		return broken{s, s.err}
	}
	events := []deshi.Event{e}
	for len(events) < cap(s.events) {
		select {
		case e, ok := <-s.events:
			if !ok {
				return happened{s, events}
			}
			events = append(events, e)
		default:
			return happened{s, events}
		}
	}
	return happened{s, events}
}

// read gets all that a chat has so far.
func (u *ui) read(chat *deshi.Session) tea.Cmd {
	ctx, harness := u.ctx, u.harness
	return func() tea.Msg {
		o := history(ctx, chat, nil)
		o.servers = projectServers(harness, chat.Info().Folder).text
		return o
	}
}

func history(ctx context.Context, chat, before *deshi.Session) opened {
	o := opened{chat: chat, before: before}
	for e, err := range chat.History(ctx) {
		if err != nil {
			return opened{err: err}
		}
		o.events = append(o.events, e)
	}
	return o
}

// project is what a folder's .mcp.json lets a chat start or reach.
type project struct {
	text   string            // for the user, "" for nothing
	digest [sha256.Size]byte // of the whole entries: the text leaves out a lot
}

// projectServers says what a project may start or reach by its .mcp.json. As with deshi, its next message does that without asking. Arguments and
// addresses can have keys in them, so they are left out.
//
// The number comes first and each server has little room, so that no entry can push
// another one off the screen unseen.
func projectServers(harness *deshi.Harness, folder string) project {
	const most, wide = 3, 30
	servers, err := harness.ProjectMCPServers(folder)
	if err != nil {
		return project{text: "The project's .mcp.json can't be read: " + err.Error()}
	}
	whole := sha256.New()
	for _, s := range servers {
		_, _ = fmt.Fprintf(whole, "%q %q %q %t %t\n", s.Source, s.Name, s.Entry(), s.Off, s.Err != nil) // a hash takes all
	}
	p := project{digest: [sha256.Size]byte(whole.Sum(nil))}
	brief := func(text string) string {
		return ansi.Truncate(strings.ReplaceAll(exact(text), "\n", "\u240a"), wide, "...")
	}
	var names []string
	programs := 0
	for _, s := range servers {
		switch {
		case s.Off || s.Err != nil:
		case s.Kind == deshi.MCPLocal:
			programs++
			command := brief(s.Command)
			if len(s.Args) > 0 {
				command += " ..."
			}
			names = append(names, brief(s.Name)+" (runs "+command+")")
		default:
			names = append(names, brief(s.Name)+" (remote)")
		}
	}
	if names == nil {
		return p
	}
	p.text = fmt.Sprintf("Messages here use the project's .mcp.json without asking. Servers: %d, of which start a program: %d. ", len(names), programs)
	if n := len(names) - most; n > 0 {
		p.text += strings.Join(names[:most], ", ") + fmt.Sprintf(" and %d more, see deshi mcp list", n)
		return p
	}
	p.text += strings.Join(names, ", ")
	return p
}

// open goes over to another chat, and closes the one before once that is there.
func (u *ui) open(id string) tea.Cmd {
	u.opening = true
	ctx, harness, before := u.ctx, u.harness, u.chat
	return func() tea.Msg {
		chat, err := harness.Open(ctx, id)
		if err != nil {
			return opened{err: err}
		}
		o := history(ctx, chat, before)
		o.servers = projectServers(harness, chat.Info().Folder).text
		if o.err != nil {
			o.err = errors.Join(o.err, chat.Close(ctx))
		}
		return o
	}
}

func closeChat(ctx context.Context, chat *deshi.Session) tea.Cmd {
	return func() tea.Msg {
		if err := chat.Close(ctx); err != nil {
			return told{"The other chat wasn't closed well", err}
		}
		return nil
	}
}

// say sends what the user typed. A new chat begins with its first message.
func (u *ui) say(text string) tea.Cmd {
	p := deshi.Prompt{ID: rand.Text(), Text: text, Slash: text}
	u.sending = append(u.sending, p)
	u.loose = false
	u.tell("", nil)
	if u.chat != nil {
		return u.deliver(p)
	}
	u.opening = true
	ctx, harness, folder, picked := u.ctx, u.harness, u.folder, u.picked
	return func() tea.Msg {
		chat, err := harness.Create(ctx, folder, picked)
		if err != nil {
			return opened{err: err}
		}
		return history(ctx, chat, nil)
	}
}

// deliver starts a turn with a prompt, or steers the one that runs. Which it is can
// change at any time: a command that ends in the background starts a turn too.
func (u *ui) deliver(p deshi.Prompt) tea.Cmd {
	ctx, chat, running := u.waiting, u.chat, u.script.running
	return func() tea.Msg {
		for {
			if running {
				taken, err := chat.Steer(ctx, p)
				if taken {
					return sent{chat, p, nil}
				}
				if err = errors.Join(err, ctx.Err()); err != nil {
					return sent{chat, p, err}
				}
			}
			// This one doesn't wait, so there is nothing to take back.
			err := chat.Send(context.WithoutCancel(ctx), p)
			if !errors.Is(err, deshi.ErrRunning) {
				return sent{chat, p, err}
			}
			running = true
		}
	}
}

// interrupt stops the turn. What waits for it goes back into the input: it would
// start another turn at once.
func (u *ui) interrupt() tea.Cmd {
	u.recall()
	u.waiting, u.recall = context.WithCancel(u.ctx)
	u.tell("Stopping", nil)
	ctx, chat := u.ctx, u.chat
	return func() tea.Msg {
		if err := chat.Stop(ctx); err != nil {
			return told{"", err}
		}
		return told{"Stopped. /continue goes on without a new message", nil}
	}
}

// choose takes a model, for the chat or for a new one.
func (u *ui) choose(o deshi.Options) tea.Cmd {
	u.picked = o
	u.tell("", nil)
	if u.chat == nil {
		return nil
	}
	ctx, chat := u.ctx, u.chat
	return func() tea.Msg {
		err := chat.SetOptions(ctx, o)
		if errors.Is(err, deshi.ErrRunning) {
			return told{"The model stays as it is until the turn has ended", err}
		}
		return told{"", err}
	}
}

// do runs what only gives an error.
func (u *ui) do(f func(context.Context) error) tea.Cmd {
	ctx := u.ctx
	u.tell("", nil)
	return func() tea.Msg { return told{"", f(ctx)} }
}

type refreshed told

// refresh asks the servers for their models.
func (u *ui) refresh() tea.Cmd {
	u.tell("Asking the servers for their models", nil)
	ctx, harness := u.ctx, u.harness
	return func() tea.Msg {
		connections, err := harness.Connections()
		for _, c := range connections {
			within, cancel := context.WithTimeout(ctx, 30*time.Second)
			if _, failed := harness.Refresh(within, c.Name); failed != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", c.Name, failed))
			}
			cancel()
		}
		return refreshed{"", err}
	}
}

// refreshed shows the new lists, if the user still picks from the old ones.
func (u *ui) refreshed(msg refreshed) {
	if u.picker != nil && u.picker.refresh != nil {
		typed := u.picker.typed
		u.pickModel()
		u.picker.typed = typed
	}
	u.tell(msg.text, msg.err)
}

// freshen gets the public list of models if its copy is old. It fills in what servers
// leave out, so that it doesn't come is no news for the user.
func (u *ui) freshen() tea.Cmd {
	ctx, harness := u.ctx, u.harness
	return func() tea.Msg {
		_ = harness.RefreshCatalog(ctx)
		return nil
	}
}

// meter is what the chat has used, by the last count.
type meter struct {
	context deshi.ContextReport
	total   deshi.Totals
	plan    bool // the user's plan pays, not a key
	known   bool
	busy    bool // it is counted now
	again   bool // and there is more to count
}

type measured struct {
	chat    *deshi.Session
	context deshi.ContextReport
	total   deshi.Totals
	plan    bool
	err     error
}

// measure counts anew. The library reads the log for that, so it is done once at a
// time.
func (u *ui) measure() tea.Cmd {
	if u.meter.busy {
		u.meter.again = true
		return nil
	}
	u.meter.busy, u.meter.again = true, false
	ctx, harness, chat, connection := u.ctx, u.harness, u.chat, u.script.options.Connection
	return func() tea.Msg {
		m := measured{chat: chat}
		var account deshi.Account
		m.context, account, m.err = chat.Snapshot(ctx)
		m.total = account.Total
		connections, _ := harness.Connections() // a broken one is told where models are picked
		for _, c := range connections {
			m.plan = m.plan || c.Name == connection && c.Account == deshi.AccountChatGPT
		}
		return m
	}
}

func (u *ui) measured(msg measured) tea.Cmd {
	if msg.chat != u.chat {
		return nil
	}
	u.meter.busy = false
	if msg.err != nil {
		u.tell("The context and the cost can't be counted", msg.err)
		return nil
	}
	u.meter.context, u.meter.total, u.meter.plan, u.meter.known = msg.context, msg.total, msg.plan, true
	if u.meter.again {
		return u.measure()
	}
	return nil
}

// withWayOut says what helps if the prompt names a skill that can't be used.
func withWayOut(err error) error {
	refused, ok := errors.AsType[*deshi.SkillError](err)
	switch {
	case !ok:
		return err
	case refused.Off:
		return fmt.Errorf("%w. This turns it on: deshi skills on %s", err, refused.Name)
	default:
		return fmt.Errorf("%w. The skill is in %s", err, refused.File)
	}
}
