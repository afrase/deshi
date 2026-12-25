package deshi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi/fake"
)

// farOven is a server that the harness gives up on.
type farOven struct {
	*oven

	alive chan func() // gets the function for a sign of life
}

func (farOven) silence() time.Duration { return 5 * time.Minute }

func (f farOven) callAlive(ctx context.Context, _ string, _ json.RawMessage, alive func()) (ToolResult, error) {
	f.alive <- alive
	<-ctx.Done()
	return ToolResult{Text: "Too late."}, ctx.Err()
}

// A server that falls silent is given up, and one that shows signs of life
// after an hour. What is asked after it still runs.
func TestACallIsGivenUp(t *testing.T) {
	for name, c := range map[string]struct {
		signs int // of life; -1: they go on
		want  string
	}{
		"silent":        {0, "[no answer after N min. It may or may not have been done]"},
		"after a while": {3, "[no answer after N min. It may or may not have been done]"},
		"an hour":       {-1, "[no answer after N h 0 min. It may or may not have been done]"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBakery(t, nil, fake.Reply{uses(`{"server":"oven","tool":"clean","arguments":{}}`), fake.Command{Command: "echo rye"}}, fake.Reply{fake.Text("Fine.")})
			b.time.stop()
			far := farOven{newOven(nil), make(chan func(), 1)}
			chat := b.create()
			chat.Serve(far)
			chat.say("Clean it")
			alive := <-far.alive
			if waits := b.time.asked(); len(waits) != 2 || waits[0] != 5*time.Minute || waits[1] != time.Hour {
				t.Fatalf("it waits %s", waits)
			}
			if c.signs < 0 {
				b.time.over(1)
			}
			for i := range c.signs {
				alive()
				alive()
				b.time.over(min(i, 1)) // the hour is the first after that
				waits := b.time.asked()
				if last := waits[len(waits)-1]; last > 5*time.Minute || last < 4*time.Minute {
					t.Errorf("after a sign of life it waits %s", last)
				}
			}
			if c.signs >= 0 {
				b.time.over(min(c.signs, 1))
			}
			chat.ends(1)
			got := told(chat.closeAndCompare())
			if want := "command\nresult c1 stopped " + c.want + "\ncommand\nresult c2 ended rye\n[exit 0, T s]\nrequest\nreply end Fine.\nend done"; !strings.HasSuffix(got, want) {
				t.Errorf("got\n%s", got)
			}
			if n := len(b.time.asked()); n != 2+max(c.signs, 0) {
				t.Errorf("it waited %d times", n)
			}
		})
	}
}
