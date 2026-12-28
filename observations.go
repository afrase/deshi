package deshi

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/afrase/deshi/internal/log"
)

// Only credit a direct read when the complete output matches the skill
// version discovered before the command. A mention or partial read is
// insufficient. This says nothing about whether the model followed it.
func (s *Session) readSkill(command string, r log.Result) *log.Skill {
	if s.skills == nil || r.Bytes <= 0 || r.Bytes > int64(len(r.Text)) || !strings.Contains(command, "SKILL.md") {
		return nil
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(command), "cat ")
	if !ok {
		return nil
	}
	path = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(path), "-- "))
	for _, f := range s.skills.found {
		if !f.ForModel() {
			continue
		}
		relative, err := filepath.Rel(s.first.Folder, f.File)
		equal := func(file string) bool { return path == file || path == forBash(file) || path == "'"+file+"'" }
		if (equal(f.File) || err == nil && (equal(relative) || equal("./"+relative))) && f.Matches(r.Text[:r.Bytes]) {
			return &log.Skill{Name: f.Name, File: f.File}
		}
	}
	return nil
}

// Connection startup is part of a lookup or a call, never extra time.
// A cancelled lookup can return while the connection is still ending.
type connectionKey struct{}
type connectionTime struct{ count, ms atomic.Int64 }

func (c *connectionTime) start() func() {
	at := time.Now()
	return func() { c.ms.Add(time.Since(at).Milliseconds()); c.count.Add(1) }
}

func (c *connectionTime) record(r *log.Result, lookup int64) {
	r.LookupMS = lookup
	r.Starts = int(c.count.Load())
	r.StartupMS = c.ms.Load()
}
