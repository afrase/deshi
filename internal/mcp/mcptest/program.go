package mcptest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"testing"
)

// variable has the script for a test's own program that is to be a server.
const variable = "DESHI_TEST_MCP_SERVER"

// Main makes this process a server if it was started as one, and never returns
// then. A TestMain has to call it first.
func Main() {
	text, ok := os.LookupEnv(variable)
	if !ok {
		return
	}
	var script Script
	if err := json.Unmarshal([]byte(text), &script); err != nil {
		panic(err)
	}
	os.Exit(serve(script)) //nolint:revive // this process is the server and nothing else
}

// Command gives the program that is this server, and what its environment has to
// have. The package that tests with it calls Main.
func (s Script) Command(tb testing.TB) (path string, env []string) {
	tb.Helper()
	path, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}
	// The race detector would wait for a second at each end.
	return path, []string{variable + "=" + string(encode(s)), "GORACE=atexit_sleep_ms=0"}
}

// output is the way back of a program.
type output struct{ mu sync.Mutex }

func (o *output) send(message any) {
	o.raw(string(encode(message)) + "\n")
}

func (o *output) raw(text string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = os.Stdout.WriteString(text) // nobody may be there any more
}

func (*output) die() {
	fmt.Fprintln(os.Stderr, "the oven is on fire")
	os.Exit(3) //nolint:revive // that is what it is asked to do
}

func serve(script Script) int {
	write := func(string) {}
	if script.Journal != "" {
		w, err := remote(script.Journal)
		if err != nil {
			panic(err)
		}
		write = w
	}
	write("start")
	out := &output{}
	out.raw(script.Rubbish)
	fmt.Fprint(os.Stderr, script.Weep)
	if script.Exit != 0 {
		return script.Exit
	}
	if script.Stubborn {
		signal.Ignore(syscall.SIGTERM)
	}
	c := newCore(script, write)
	stop := c.listen(out.send)
	defer stop()
	running := calls{cancels: map[string]context.CancelFunc{}}
	in := bufio.NewReader(os.Stdin)
	listed := false
	for {
		text, err := in.ReadBytes('\n')
		if err != nil {
			write("no more input")
			if script.Stubborn {
				select {}
			}
			return 0
		}
		var m message
		if err := json.Unmarshal(text, &m); err != nil {
			panic(err)
		}
		if m.Method == "notifications/cancelled" {
			running.cancel(m)
			continue
		}
		if m.ID == nil {
			continue
		}
		listed = listed || m.Method == "tools/list"
		if script.Flood != "" && listed && m.Method == "" {
			select {} // it reads no more
		}
		go c.handle(running.begin(m), m, out)
	}
}

// calls are what the client may call off, by the number of the request.
type calls struct{ cancels map[string]context.CancelFunc }

func (c calls) begin(m message) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancels[string(m.ID)] = cancel
	return ctx
}

func (c calls) cancel(m message) {
	var params struct{ RequestID json.RawMessage }
	_ = json.Unmarshal(m.Params, &params) // then it is of no request
	if cancel := c.cancels[string(params.RequestID)]; cancel != nil {
		cancel()
	}
}
