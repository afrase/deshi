package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/afrase/deshi/internal/shell"
)

// maxMessage is how large one message may be, so that a server without an end
// to it can't fill the memory.
const maxMessage = 16 << 20

// late is how long to wait for a few last words of a program that has ended, if
// something it left behind still holds its output.
const late = 200 * time.Millisecond

var errTooLong = fmt.Errorf("it sent a message of more than %d MiB", maxMessage>>20)

// process is a server that runs on this computer and speaks over its input and
// output. The SDK gets whole messages from it and never sees what else it writes.
type process struct {
	program *shell.Program
	in      *os.File
	clean   blank
	sieve   *sieve
	last    tail // of what it wrote that was no message

	messages chan jsonrpc.Message
	silent   chan struct{} // closed when its output has ended
	err      error         // why; set before silent is closed
	quiet    chan struct{} // closed when the last words are in too
	dropped  chan struct{} // closed when nobody wants its messages any more
	drop     sync.Once
	writing  chan struct{} // holds a word while someone writes
}

// startProcess runs the server. It gives errors in words for the user.
func startProcess(config Config, clean blank, sieve *sieve) (*process, error) {
	files := make([]*os.File, 0, 6)
	closeAll := func(files []*os.File) {
		for _, f := range files {
			_ = f.Close()
		}
	}
	for range 3 {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(files)
			return nil, fmt.Errorf("its pipes could not be made: %w", err)
		}
		files = append(files, r, w)
	}
	stdin, in, out, stdout, errs, stderr := files[0], files[1], files[2], files[3], files[4], files[5]
	program, err := shell.StartProgram(shell.ProgramSpec{
		Name: config.Command, Args: config.Args, Dir: config.Dir, Env: config.Env,
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
	})
	if err != nil {
		closeAll(files)
		return nil, err
	}
	closeAll([]*os.File{stdin, stdout, stderr})
	p := &process{
		program: program, in: in, clean: clean, sieve: sieve,
		messages: make(chan jsonrpc.Message),
		silent:   make(chan struct{}),
		quiet:    make(chan struct{}),
		dropped:  make(chan struct{}),
		writing:  make(chan struct{}, 1),
	}
	go func() {
		defer close(p.silent)
		defer func() { _ = out.Close() }()
		p.err = errors.New("an internal error") // if it doesn't get to say more
		defer func() { _ = recover() }()
		p.err = p.listen(out)
	}()
	go func() {
		defer close(p.quiet)
		defer func() { _ = errs.Close() }()
		defer func() { _ = recover() }()
		p.drain(errs)
		<-p.silent // that has last words too
	}()
	go func() {
		defer func() { _ = recover() }()
		<-program.Gone()
		// What left the session may hold them open for as long as it likes.
		_ = out.SetReadDeadline(time.Now().Add(late))
		_ = errs.SetReadDeadline(time.Now().Add(late))
	}()
	return p, nil
}

// drain keeps the end of what the server writes for people. It has to be read in
// any case, or the server hangs on a full pipe.
func (p *process) drain(r io.Reader) {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		p.last.add(buf[:n])
		if err != nil {
			return
		}
	}
}

// listen passes on the messages of the server until its output ends. A line
// that is none is kept with its last words: some print there why they give up.
func (p *process) listen(out io.Reader) error {
	r := bufio.NewReaderSize(out, 64<<10)
	for {
		line, err := readLine(r)
		if errors.Is(err, errTooLong) {
			return err
		}
		messages := decode(line)
		if len(messages) == 0 {
			p.last.add(line)
		}
		for _, m := range messages {
			if !p.sieve.lets(m) {
				continue
			}
			select {
			case p.messages <- m:
			case <-p.dropped:
				return io.EOF
			}
		}
		if err != nil {
			return io.EOF
		}
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxMessage {
			return nil, errTooLong
		}
		line = append(line, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

// decode gives the messages in a line, and none if it is something else. Older
// versions of the protocol allow several in one.
func decode(line []byte) []jsonrpc.Message {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	parts := []json.RawMessage{line}
	if line[0] == '[' && json.Unmarshal(line, &parts) != nil {
		return nil
	}
	var messages []jsonrpc.Message
	for _, part := range parts {
		if m, err := jsonrpc.DecodeMessage(part); err == nil {
			messages = append(messages, m)
		}
	}
	return messages
}

// write hands the server a message. It returns when ctx is done, also if the
// server doesn't read.
func (p *process) write(ctx context.Context, m jsonrpc.Message) error {
	if r, ok := m.(*jsonrpc.Response); ok {
		defer p.sieve.answered(r.ID)
	}
	data, err := jsonrpc.EncodeMessage(m)
	if err != nil {
		return err
	}
	select {
	case p.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.writing }()
	if err := ctx.Err(); err != nil {
		return err
	}
	gaveUp := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = p.in.SetWriteDeadline(time.Now())
		close(gaveUp)
	})
	n, err := p.in.Write(append(data, '\n'))
	if !stop() {
		<-gaveUp
		_ = p.in.SetWriteDeadline(time.Time{})
	}
	if r, ok := m.(*jsonrpc.Request); ok && r.IsCall() && n > 0 {
		deliveryOf(ctx).handedOver()
	}
	if err != nil && n > 0 {
		_ = p.in.Close() // half a message is there, so no other can follow
	}
	return err
}

func (p *process) begin() sdk.Transport { return &pipe{process: p, closed: make(chan struct{})} }

// leave closes the server's input, which ends all that waits for it to read.
func (p *process) leave() {
	p.drop.Do(func() { close(p.dropped) })
	_ = p.in.Close()
}

// end returns when nothing of the server is left.
func (p *process) end(session io.Closer) {
	p.leave()
	if session != nil {
		_ = session.Close()
	}
	p.program.Stop()
	<-p.quiet
}

// wrong puts in words why a request has failed. If the server has ended that is
// the reason, and what it wrote last says more than any error of ours.
func (p *process) wrong(d *delivery, err error) *Error {
	d.mu.Lock()
	e := &Error{NotRun: !d.sent}
	d.mu.Unlock()
	if answer := said(err); answer != nil {
		e.Text, e.answered = answer.Message, true
		return e
	}
	select {
	case <-p.silent:
	default:
		e.Text = err.Error()
		return e
	}
	e.Text = p.err.Error()
	if !errors.Is(p.err, io.EOF) {
		return e
	}
	// Its output ends a moment before it does. One that closed its output and goes
	// on will be stopped, so that is not worth a wait.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-p.program.Exited():
		e.Text = "it ended"
		switch code, signal := p.program.Exit(); {
		case signal != 0:
			e.Text += fmt.Sprintf(" by signal %d", signal)
		case code >= 0:
			e.Text += fmt.Sprintf(" with exit code %d", code)
		}
	case <-timer.C:
		e.Text = "it closed its output"
	}
	select {
	case <-p.quiet:
	case <-timer.C:
	}
	return e
}

func (p *process) words() string { return p.last.words(p.clean) }

// pipe is one connection of the SDK over the process. It may have a second one,
// if the server refuses to begin in the way that the first one did.
type pipe struct {
	*process

	closed chan struct{}
	once   sync.Once
}

func (c *pipe) Connect(context.Context) (sdk.Connection, error) { return c, nil }

func (c *pipe) SessionID() string { return "" }

func (c *pipe) Read(ctx context.Context) (jsonrpc.Message, error) {
	select {
	case <-c.closed:
		return nil, io.EOF
	default:
	}
	select {
	case m := <-c.messages:
		return m, nil
	case <-c.silent:
		return nil, c.err
	case <-c.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *pipe) Write(ctx context.Context, m jsonrpc.Message) error {
	select {
	case <-c.closed:
		return io.ErrClosedPipe
	default:
		return c.write(ctx, m)
	}
}

func (c *pipe) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
