package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/cmd/internal/chat"
)

// ui is the screen. Only Bubble Tea's own goroutine touches it: all that may take
// its time runs in a tea.Cmd and comes back as a message.
type ui struct {
	ctx     context.Context //nolint:containedctx // the program's: a tea.Cmd gets none
	harness *deshi.Harness
	folder  string        // of new chats
	picked  deshi.Options // the model for a new chat
	servers project       // what the project there may start

	chat    *deshi.Session // nil until a new chat has its first message
	script  *transcript
	stream  *stream // nil while there is no chat, or while it is read
	opening bool    // a chat is made or read

	// What was typed and isn't in the log yet. recall takes back what waits for the
	// turn that runs.
	sending []deshi.Prompt
	waiting context.Context //nolint:containedctx // as above
	recall  context.CancelFunc

	meter meter

	input    textarea.Model
	slash    *slashMenu
	picker   *picker // nil for none
	help     bool
	helpTop  int
	browsing bool   // the keys go to the transcript
	cursor   *block // the one that is picked there
	top      int    // the first line of the transcript that is shown
	loose    bool   // it stays there, and doesn't go down with what comes in
	room     int    // how many lines of it are shown
	pad      int    // space at either edge
	framed   bool   // room for the border of the editor
	width    int    // between the margins
	height   int

	notice  string // what the user should know now
	bad     bool   // it is an error
	leaving bool   // the next Ctrl+C ends the program
	spin    spinner.Model
	ticking bool
	now     time.Time
}

func newUI(ctx context.Context, harness *deshi.Harness, folder string, picked deshi.Options, chat *deshi.Session) *ui {
	u := &ui{ctx: ctx, harness: harness, folder: folder, picked: picked, chat: chat, script: newTranscript(), now: time.Now()}
	u.servers = projectServers(harness, folder)
	u.waiting, u.recall = context.WithCancel(ctx)
	u.spin = spinner.New(spinner.WithSpinner(spinner.MiniDot))
	u.input = textarea.New()
	u.input.Prompt = "> "
	u.input.ShowLineNumbers = false
	u.input.CharLimit = 0
	u.input.DynamicHeight, u.input.MinHeight, u.input.MaxHeight = true, 1, 8
	u.input.MaxContentHeight = 10_000 // else it takes no more lines than it shows
	u.input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
	styles := u.input.Styles()
	plainState := textarea.StyleState{Prompt: styleUser, Placeholder: styleDim, Selection: stylePicked}
	styles.Focused, styles.Blurred = plainState, plainState
	u.input.SetStyles(styles)
	u.input.SetVirtualCursor(false)
	return u
}

// Init starts what doesn't wait for a key.
func (u *ui) Init() tea.Cmd {
	cmds := []tea.Cmd{u.input.Focus(), u.freshen()}
	switch {
	case u.chat != nil:
		u.opening = true
		cmds = append(cmds, u.read(u.chat))
	case u.picked.Model == "":
		u.pickModel()
	}
	return tea.Batch(cmds...)
}

// The messages that come back.
type (
	// opened has a chat that was made or read, with its events so far.
	opened struct {
		chat   *deshi.Session
		before *deshi.Session // the one to close, nil for none
		events []deshi.Event
		err    error

		servers string // what its project may start
	}
	// sent says what became of a prompt.
	sent struct {
		chat   *deshi.Session
		prompt deshi.Prompt
		err    error
	}
	// told is something for the user to know.
	told struct {
		text string
		err  error
	}
)

// Update takes a message.
func (u *ui) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	u.now = time.Now()
	cmd := u.take(msg)
	return u, cmd
}

func (u *ui) take(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		u.resize(msg.Width, msg.Height)
		return u.write(msg) // refresh wrapping before the editor scrolls to the cursor
	case tea.KeyPressMsg:
		return u.press(msg)
	case tea.PasteMsg:
		if u.picker == nil {
			u.help, u.helpTop = false, 0
			return u.write(msg)
		}
		u.picker.write(msg.Content)
	case slashSkills:
		if msg.menu == u.slash {
			u.slash.skills = msg.skills
			u.slash.filter(u.input.Value())
		}
	case opened:
		return u.opened(msg)
	case happened:
		return u.happened(msg)
	case broken:
		if msg.stream == u.stream {
			u.stream = nil
			u.tell("The chat can't be followed any more", msg.err)
		}
	case sent:
		u.sent(msg)
	case measured:
		return u.measured(msg)
	case chats:
		u.listed(msg)
	case refreshed:
		u.refreshed(msg)
	case told:
		if msg != (told{}) {
			u.tell(msg.text, msg.err)
		}
	case spinner.TickMsg:
		if !u.script.running {
			u.ticking = false
			return nil
		}
		var cmd tea.Cmd
		u.spin, cmd = u.spin.Update(msg)
		return cmd
	default:
		return u.write(msg)
	}
	return nil
}

// write gives a message to the box for the input.
func (u *ui) write(msg tea.Msg) tea.Cmd {
	before := u.slashPrefix()
	var cmd tea.Cmd
	u.input, cmd = u.input.Update(msg)
	if after := u.slashPrefix(); after != before {
		return tea.Batch(cmd, u.suggest(after))
	}
	return cmd
}

// tell shows a line, or the error in its place. Without either the old one goes.
func (u *ui) tell(text string, err error) {
	u.notice, u.bad = text, err != nil
	if err == nil {
		return
	}
	u.notice = err.Error()
	if text != "" {
		u.notice = text + ": " + u.notice
	}
}

// opened shows a chat. Its new events follow from the last one that it has.
func (u *ui) opened(msg opened) tea.Cmd {
	u.opening = false
	if msg.err != nil {
		u.giveBack()
		u.tell("", msg.err)
		return nil
	}
	fresh := u.chat == nil
	if msg.chat != u.chat {
		u.meter = meter{}
	}
	u.chat, u.script, u.loose, u.browsing, u.cursor = msg.chat, newTranscript(), false, false, nil
	for _, e := range msg.events {
		u.script.take(e)
	}
	if u.script.copied > 0 && u.script.seen <= u.script.copied {
		u.script.settle()
	}
	u.stream = follow(u.ctx, msg.chat, u.script.seen+1)
	cmds := []tea.Cmd{u.stream.next, u.measure(), u.clock()}
	if u.slash != nil {
		cmds = append(cmds, u.suggest(u.slashPrefix()))
	}
	if msg.before != nil {
		cmds = append(cmds, closeChat(u.ctx, msg.before))
	}
	if msg.servers != "" && !fresh { // a new chat has said it before its first message
		u.tell(msg.servers, nil)
	}
	if fresh {
		for _, p := range u.sending { // its first message
			cmds = append(cmds, u.deliver(p))
		}
	}
	return tea.Batch(cmds...)
}

func (u *ui) happened(msg happened) tea.Cmd {
	if msg.stream != u.stream {
		return nil // of a chat that was left
	}
	count := false
	for _, e := range msg.events {
		switch b := e.Body.(type) {
		case deshi.Rewound:
			// Another program has gone back in the chat. What stands is read anew.
			u.stream.stop()
			u.stream, u.opening = nil, true
			return u.read(u.chat)
		case deshi.Input:
			u.arrived(b.ID)
		case deshi.OptionsChanged, deshi.Reply, deshi.RequestVoid, deshi.CommandResult, deshi.Compacted, deshi.Shrunk, deshi.TurnEnded:
			count = true
		default:
		}
		if end, ok := e.Body.(deshi.TurnEnded); ok && end.Error != nil && end.Error.Kind == deshi.KindNoMoney && u.meter.plan {
			u.tell("What your plan has left: "+deshi.ChatGPTUsage, nil)
		}
		u.script.take(e)
	}
	cmds := []tea.Cmd{u.stream.next, u.clock()}
	if count {
		cmds = append(cmds, u.measure())
	}
	return tea.Batch(cmds...)
}

// arrived takes a prompt off the list of those that wait.
func (u *ui) arrived(id string) {
	u.sending = slices.DeleteFunc(u.sending, func(p deshi.Prompt) bool { return p.ID == id })
}

func (u *ui) sent(msg sent) {
	u.arrived(msg.prompt.ID)
	if msg.chat != u.chat || msg.err == nil {
		return
	}
	u.restore(msg.prompt.Text)
	if !errors.Is(msg.err, context.Canceled) { // else the user stopped the turn that it waited for
		u.tell("", chat.PromptError(msg.err))
	}
}

// giveBack puts what couldn't be sent into the input again.
func (u *ui) giveBack() {
	for _, p := range slices.Backward(u.sending) {
		u.restore(p.Text)
	}
	u.sending = nil
}

func (u *ui) restore(text string) {
	if now := u.input.Value(); strings.TrimSpace(now) != "" {
		text += "\n" + now
	}
	u.slash = nil
	u.input.SetValue(text)
	u.write(nil) // scroll to the end of a restored multiline message
}

// clock starts one chain of spinner ticks. It stops with the turn.
func (u *ui) clock() tea.Cmd {
	if u.ticking || !u.script.running {
		return nil
	}
	u.ticking = true
	return u.spin.Tick
}
