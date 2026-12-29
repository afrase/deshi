package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/afrase/deshi"
	"github.com/afrase/deshi/fake"
)

func TestLowerEffortNotice(t *testing.T) {
	var errs bytes.Buffer
	tellChanged(deshi.OptionsChanged{Refused: "ultra", Effort: "max"}, streams{err: &errs})
	if got := errs.String(); got != "The server rejected effort ultra. Using max instead.\n" {
		t.Errorf("got %q", got)
	}
}

// Another program has a turn after the command has opened the chat. The answer to
// that is not the one to print.
func TestAnotherProgramAnswersFirst(t *testing.T) {
	for name, c := range map[string]struct {
		json bool
		want string
	}{
		"text": {false, "The second answer.\n"},
		"json": {true, "turn input request reply end"},
	} {
		t.Run(name, func(t *testing.T) {
			shop := newShop(t, fake.Reply{fake.Text("The first answer.")}, fake.Reply{fake.Text("The second answer.")})
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			program := func() *deshi.Harness {
				h, err := deshi.New(deshi.Config{Home: shop.home})
				must(err)
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					if err := h.Close(ctx); err != nil {
						t.Error(err)
					}
				})
				return h
			}
			other := program()
			must(other.SaveConnection(deshi.Connection{Name: "work", BaseURL: shop.url, API: deshi.APIMessages}))
			must(other.SetKey("work", []byte(secret)))
			_, err := other.Refresh(t.Context(), "work")
			must(err)
			theirs, err := other.Create(t.Context(), shop.folder, deshi.Options{Connection: "work", Model: "baker-1"})
			must(err)

			r := request{resume: theirs.Info().ID, prompt: "And the second?", json: c.json}
			ours, err := r.session(t.Context(), program())
			must(err)
			must(theirs.Send(t.Context(), deshi.Prompt{Text: "What is the first?"}))
			for e, err := range theirs.Events(t.Context(), 0) {
				must(err)
				if _, over := e.Body.(deshi.TurnEnded); over {
					break
				}
			}
			must(theirs.Close(t.Context())) // which returns when the chat is free

			var out, errs bytes.Buffer
			must(r.play(t.Context(), ours, streams{out: &out, err: &errs}))
			got := out.String()
			if c.json {
				var kinds []string
				for line := range strings.Lines(got) {
					var e struct{ Event string }
					must(json.Unmarshal([]byte(line), &e))
					if e.Event != "text" {
						kinds = append(kinds, e.Event)
					}
				}
				got = strings.Join(kinds, " ")
			}
			if got != c.want || strings.Contains(out.String(), "first") {
				t.Errorf("got %q of %q", got, &out)
			}
		})
	}
}

// The turn of another program may also end between the look at the chat and the
// message, so the command knows its own by the message.
func TestTheTurnWithAMessage(t *testing.T) {
	broken := errors.New("a crumb")
	all := []deshi.Event{
		{N: 1, Body: deshi.OptionsChanged{Model: "old"}},
		{N: 2, Body: deshi.TurnStarted{Turn: 1}}, {N: 3, Body: deshi.Input{ID: "a"}},
		{N: 4, Body: deshi.OptionsChanged{Refused: "max"}}, {N: 5, Body: deshi.Reply{Text: "theirs"}}, {N: 6, Body: deshi.TurnEnded{Turn: 1}},
		{N: 7, Body: deshi.CommandEnded{Call: "c1"}}, {N: 8, Body: deshi.OptionsChanged{Model: "new"}},
		{N: 9, Body: deshi.TurnStarted{Turn: 2}}, {N: 10, Body: deshi.Input{ID: "b"}},
		{Body: deshi.Text{Text: "ou"}}, {N: 11, Body: deshi.Reply{Text: "ours"}}, {N: 12, Body: deshi.TurnEnded{Turn: 2}},
	}
	events := func(yield func(deshi.Event, error) bool) {
		for _, e := range all {
			if !yield(e, nil) {
				return
			}
		}
		yield(deshi.Event{}, broken)
	}
	numbers := func(events iter.Seq2[deshi.Event, error]) (got []int64, err error) {
		for e, wrong := range events {
			if wrong != nil {
				err = wrong
				continue
			}
			got = append(got, e.N)
		}
		return got, err
	}
	for id, want := range map[string][]int64{"b": {8, 9, 10, 0, 11, 12}, "c": nil} {
		if got, err := numbers(turnWith(events, id)); !slices.Equal(got, want) || !errors.Is(err, broken) {
			t.Errorf("of %s it has %v, %v", id, got, err)
		}
	}
	for e, err := range turnWith(events, "b") { // whoever has enough may stop anywhere
		if err != nil || e.N == 9 {
			break
		}
	}
}
