package notes

import (
	"fmt"
	"strconv"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/view"
)

func job(call, status, out string, extra ...[2]string) string {
	attrs := [][2]string{{"id", call}, {"status", status}}
	if out != "" {
		out = view.Shown(out)
	}
	return view.Tag("job", append(attrs, extra...), out)
}

// Running is the handoff itself, not another message after the result.
func Running(call, out string, pid int, stop string) string {
	var attrs [][2]string
	if pid > 0 {
		attrs = append(attrs, [2]string{"pid", strconv.Itoa(pid)})
	}
	if stop != "" {
		attrs = append(attrs, [2]string{"stop", stop})
	}
	return job(call, "running", out, attrs...)
}

func endedNote(c log.Command, e log.Ended) string {
	status, reason := e.How, e.Reason
	var attrs [][2]string
	switch e.How {
	case log.HowEnded:
		if e.Exit != nil {
			status = "completed"
			if *e.Exit != 0 {
				status = "failed"
			}
			attrs = append(attrs, [2]string{"exit", strconv.Itoa(*e.Exit)})
		}
	case log.HowStopped:
		if reason == "" {
			reason = "user"
		}
	case log.HowUnknown:
		// Repair saw no exit. Neither the repair time nor the log write
		// time is the end of this job.
		if reason == "" {
			reason = "interrupted"
		}
	}
	if e.How != log.HowUnknown {
		if !e.At.IsZero() {
			attrs = append(attrs, [2]string{"time", e.At.Format("15:04:05.000")})
		}
		if e.Took > 0 || !e.At.IsZero() {
			attrs = append(attrs, [2]string{"duration", fmt.Sprintf("%d.%03ds", e.Took/1000, e.Took%1000)})
		}
	}
	if reason != "" {
		attrs = append(attrs, [2]string{"reason", reason})
	}
	if e.Left {
		attrs = append(attrs, [2]string{"processes", "running"})
	}
	return job(e.Call, status, c.Out, attrs...)
}
