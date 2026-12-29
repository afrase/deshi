package engine

import (
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

// BenchmarkSharedHistory measures the reader, excluding the other program's
// writes. Each refresh starts from just before the last turn.
func BenchmarkSharedHistory(b *testing.B) {
	writer, first, err := log.Create(b.TempDir(), log.Session{})
	if err != nil {
		b.Fatal(err)
	}
	reader := newSession(&Harness{}, writer.Dir(), []log.Record{first})
	appendRecord := func(body log.Body) log.Record {
		b.Helper()
		r, err := writer.Append(body)
		if err != nil {
			b.Fatal(err)
		}
		return r
	}
	appendRecord(log.Options{Connection: "work", Model: "loaf"})
	const turns = 500
	var before, last int64
	answer := strings.Repeat("The bread is ready. ", 50)
	for i := 1; i <= turns; i++ {
		if i == turns {
			before, err = reader.logSize()
			if err != nil {
				b.Fatal(err)
			}
		}
		appendRecord(log.Turn{Turn: i})
		appendRecord(log.Input{Text: "Is it done?"})
		request := appendRecord(log.Request{Bytes: 1024})
		appendRecord(log.Reply{Request: request.N, Text: answer, Stop: log.StopEnd})
		last = appendRecord(log.End{Turn: i, How: log.EndDone}).N
	}
	if err := writer.Close(); err != nil {
		b.Fatal(err)
	}
	size, err := reader.logSize()
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"unchanged", "refresh"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(size)
			for b.Loop() {
				reader.live.n, reader.live.size = last, size
				if name == "refresh" {
					reader.live.n, reader.live.size = last-5, before
				}
				var seen int64
				for _, err := range reader.History(b.Context()) {
					if err != nil {
						b.Fatal(err)
					}
					seen++
				}
				if seen != last {
					b.Fatalf("got %d events, want %d", seen, last)
				}
			}
		})
	}
}
