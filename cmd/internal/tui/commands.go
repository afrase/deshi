package tui

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/cmd/internal/chat"
)

// command does what a line that begins with / says. Without ok it is a message for
// the model, which may name a skill.
func (u *ui) command(text string) (cmd tea.Cmd, ok bool) {
	name, rest, _ := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	switch name {
	case "/model":
		return u.modelCommand(rest), true
	case "/effort":
		return u.effortCommand(rest), true
	case "/compact":
		if u.chat == nil {
			u.tell("There is no chat yet", nil)
			return nil, true
		}
		chat := u.chat
		return u.do(func(ctx context.Context) error { return chat.Compact(ctx, rest, false) }), true
	}
	if rest != "" {
		return nil, false // the others take nothing, so these are words for the model
	}
	switch name {
	case "/help":
		u.help = true
	case "/quit":
		return tea.Quit, true
	case "/jobs":
		u.pickJob()
	case "/resume":
		if u.quiet() {
			return u.pickChat(), true
		}
	case "/new":
		if u.quiet() {
			return u.anew(), true
		}
	case "/continue":
		if u.chat == nil {
			u.tell("There is no chat yet", nil)
			return nil, true
		}
		return u.do(u.chat.Continue), true
	default:
		return nil, false
	}
	return nil, true
}

// quiet says whether the chat can be left. To leave it stops all that runs in it, so
// the user has to do that first.
func (u *ui) quiet() bool {
	switch {
	case u.script.running:
		u.tell("The turn still runs. Esc stops it", nil)
	case len(u.script.jobs()) > 0:
		u.tell("Leaving the chat would stop what runs in the background. /jobs shows it", nil)
	default:
		return true
	}
	return false
}

// anew goes to a new chat, which begins with its first message.
func (u *ui) anew() tea.Cmd {
	before := u.chat
	if before == nil {
		return nil
	}
	u.picked, u.servers = u.options(), projectServers(u.harness, u.folder)
	if u.stream != nil {
		u.stream.stop()
	}
	u.chat, u.stream, u.script, u.meter = nil, nil, newTranscript(), meter{}
	u.loose, u.browsing, u.cursor = false, false, nil
	u.tell("", nil)
	return closeChat(u.ctx, before)
}

// options is the model that is asked next.
func (u *ui) options() deshi.Options {
	if o := u.script.options; u.chat != nil && o.Model != "" {
		return deshi.Options{Connection: o.Connection, Model: o.Model, Effort: o.Effort}
	}
	return u.picked
}

func (u *ui) modelCommand(name string) tea.Cmd {
	if name == "" {
		u.pickModel()
		return nil
	}
	connection, model, ok := chat.SplitModel(name)
	if !ok {
		u.tell("The model is given as CONNECTION/MODEL", nil)
		return nil
	}
	o := deshi.Options{Connection: connection, Model: model}
	if now := u.options(); now.Model == "" {
		o.Effort = now.Effort // --effort without --model
	}
	return u.choose(o)
}

func (u *ui) effortCommand(level string) tea.Cmd {
	o := u.options()
	if o.Model == "" {
		u.pickModel()
		return nil
	}
	if level != "" {
		o.Effort = level
		return u.choose(o)
	}
	if !u.pickEffort(o, nil) {
		u.tell("This model takes no effort", nil)
	}
	return nil
}

// pickModel lists the models of all connections. It reads what is known of them and
// asks no server.
func (u *ui) pickModel() {
	p := &picker{
		title: "Choose a model", keys: "ctrl+r refresh",
		empty:   "No models yet. Press Ctrl+R to refresh. To add a connection, run:\n\ndeshi connect add NAME --url URL",
		refresh: u.refresh,
		other:   u.modelCommand,
	}
	connections, err := u.harness.Connections()
	if err != nil {
		u.tell("", err) // the others are there beside it
	}
	now := u.options()
	for _, c := range connections {
		models, err := u.harness.Models(c.Name)
		if err != nil {
			u.tell("", err)
			continue
		}
		for _, m := range models {
			o := deshi.Options{Connection: c.Name, Model: m.ID}
			if o.Connection == now.Connection && o.Model == now.Model {
				p.at = len(p.all)
			}
			p.all = append(p.all, choice{name: c.Name + "/" + m.ID, about: aboutModel(m), pick: func() tea.Cmd {
				if now.Model == "" && now.Effort != "" {
					o.Effort = now.Effort
				} else if u.pickEffort(o, func() tea.Cmd { return u.choose(o) }) {
					return nil
				}
				return u.choose(o)
			}})
		}
	}
	u.picker = p
}

func aboutModel(m deshi.Model) string {
	var about []string
	if m.Limits.Window > 0 {
		about = append(about, count(m.Limits.Window)+" tokens")
	}
	if m.API != "" {
		about = append(about, string(m.API))
	}
	return strings.Join(about, ", ")
}

// pickEffort lists the efforts that a model takes. It says no if it takes none.
func (u *ui) pickEffort(o deshi.Options, cancel func() tea.Cmd) bool {
	models, _ := u.harness.Models(o.Connection) // without them any level can be typed
	var known deshi.Model
	if i := slices.IndexFunc(models, func(m deshi.Model) bool { return m.ID == o.Model }); i >= 0 {
		known = models[i]
	}
	if known.Efforts != nil && len(known.Efforts) == 0 {
		return false
	}
	pick := func(level string) tea.Cmd {
		o.Effort = level
		return u.choose(o)
	}
	about := map[deshi.Source]string{
		deshi.FromOthers: "most models take it, nobody has confirmed it for this one",
		deshi.FromUser:   "only you say so",
	}[known.EffortsFrom]
	p := &picker{title: "Effort for " + o.Connection + "/" + o.Model, keys: "or type a level", other: pick, cancel: cancel}
	p.all = []choice{{name: "default", about: "what the server does by itself", pick: func() tea.Cmd { return pick("") }}}
	for _, level := range known.Efforts {
		if level == o.Effort {
			p.at = len(p.all)
		}
		p.all = append(p.all, choice{name: level, about: about, pick: func() tea.Cmd { return pick(level) }})
	}
	u.picker = p
	return true
}

// pickJob lists what runs in the background.
func (u *ui) pickJob() {
	p := &picker{title: "In the background", enter: "shows its output", keys: "ctrl+x stops it", empty: "Nothing runs in the background"}
	for _, t := range u.script.jobs() {
		b, chat := u.script.tools[t.call], u.chat
		p.all = append(p.all, choice{
			name: t.call, about: t.title() + ", for " + duration(u.now.Sub(t.started)),
			pick: func() tea.Cmd {
				b.toggle(true)
				u.browsing, u.cursor = true, b
				u.reveal(b)
				return nil
			},
			stop: func() tea.Cmd {
				return u.do(func(ctx context.Context) error { return chat.StopCommand(ctx, t.call) })
			},
		})
	}
	u.picker = p
}

// chats has what there is to go on in.
type chats struct {
	list []deshi.Info
	err  error
}

func (u *ui) pickChat() tea.Cmd {
	ctx, harness := u.ctx, u.harness
	return func() tea.Msg {
		list, err := harness.List(ctx, "")
		return chats{list, err}
	}
}

func (u *ui) listed(msg chats) {
	if msg.err != nil {
		u.tell("", msg.err)
	}
	here := func(i deshi.Info) int {
		if i.Folder == u.folder {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(msg.list, func(a, b deshi.Info) int { return cmp.Compare(here(a), here(b)) })
	p := &picker{title: "Go on in a chat", keys: "current folder first", empty: "There is no other chat yet"}
	for _, i := range msg.list {
		if u.chat != nil && i.ID == u.chat.Info().ID {
			continue
		}
		at := i.Updated.Local() //nolint:gosmopolitan // it is for the user, who lives by that clock
		p.all = append(p.all, choice{
			name:  cmp.Or(i.Title, "(no message)"),
			about: fmt.Sprintf("%s, %s, %s", at.Format("2006-01-02 15:04"), filepath.Base(i.Folder), i.ID),
			pick: func() tea.Cmd {
				if !u.quiet() { // a turn may have begun meanwhile
					return nil
				}
				return u.open(i.ID)
			},
		})
	}
	u.picker = p
}
