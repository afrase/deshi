package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"strings"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

// Activity counts work in the session log. Token figures estimate text and
// images delivered by the harness, once per result, before later compaction.
type Activity struct {
	SkillTokens int64            `json:"skill_catalog_tokens"`
	MCPTokens   int64            `json:"mcp_catalog_tokens"`
	Skills      []*SkillActivity `json:"skills"`
	Tools       []*ToolActivity  `json:"tools"`
}

// SkillActivity counts explicit /name loads and the tokens in their notes.
type SkillActivity struct {
	Name   string `json:"name"`
	File   string `json:"file"`
	Loads  int64  `json:"loads"`
	Tokens int64  `json:"tokens"`
}

// ToolActivity separates local discovery, calls and rejected attempts.
// StartupMS is included in time spent waiting. Repeats are per session.
type ToolActivity struct {
	Kind         string `json:"kind"` // bash, view_image, list, explain, call or rejected
	Server       string `json:"server,omitempty"`
	Tool         string `json:"tool,omitempty"`
	Calls        int64  `json:"calls"`
	Failed       int64  `json:"failed"`
	Repeated     int64  `json:"repeated"`
	Truncated    int64  `json:"truncated"`
	ResultTokens int64  `json:"result_tokens"`
	Bytes        int64  `json:"bytes"`
	WaitMS       int64  `json:"wait_ms"`
	Starts       int64  `json:"starts"`
	StartupMS    int64  `json:"startup_ms"`
}

type toolKey struct{ kind, server, tool string }

type activitySum struct {
	Activity
	skills map[log.Skill]*SkillActivity
	tools  map[toolKey]*ToolActivity
}

func (a *activitySum) skill(id log.Skill) *SkillActivity {
	if a.skills == nil {
		a.skills = map[log.Skill]*SkillActivity{}
	}
	if a.skills[id] == nil {
		v := &SkillActivity{Name: id.Name, File: id.File}
		a.Skills = append(a.Skills, v)
		a.skills[id] = v
	}
	return a.skills[id]
}

func (a *activitySum) tool(k toolKey) *ToolActivity {
	if a.tools == nil {
		a.tools = map[toolKey]*ToolActivity{}
	}
	if a.tools[k] == nil {
		v := &ToolActivity{Kind: k.kind, Server: k.server, Tool: k.tool}
		a.Tools = append(a.Tools, v)
		a.tools[k] = v
	}
	return a.tools[k]
}

func (a *activitySum) merge(b Activity) {
	a.SkillTokens += b.SkillTokens
	a.MCPTokens += b.MCPTokens
	for _, v := range b.Skills {
		s := a.skill(log.Skill{Name: v.Name, File: v.File})
		s.Loads += v.Loads
		s.Tokens += v.Tokens
	}
	for _, v := range b.Tools {
		t := a.tool(toolKey{v.Kind, v.Server, v.Tool})
		t.Calls += v.Calls
		t.Failed += v.Failed
		t.Repeated += v.Repeated
		t.Truncated += v.Truncated
		t.ResultTokens += v.ResultTokens
		t.Bytes += v.Bytes
		t.WaitMS += v.WaitMS
		t.Starts += v.Starts
		t.StartupMS += v.StartupMS
	}
}

func (a *activitySum) notes(notes []string, named *log.Skill) {
	for i, n := range notes {
		size := view.TextTokens(len(n))
		switch {
		case named != nil && i == len(notes)-1:
			s := a.skill(*named)
			s.Loads++
			s.Tokens += size
		case strings.HasPrefix(n, `<note kind="skills">`):
			a.SkillTokens += size
		case strings.HasPrefix(n, `<note kind="servers">`):
			a.MCPTokens += size
		}
	}
}

func (t *ToolActivity) result(b log.Result) {
	if b.Clipped {
		t.Truncated++
	}
	size := view.TextTokens(len(b.Text)) + int64(len(b.Images))*view.ImageTokens
	t.ResultTokens += size
	t.Bytes += b.Bytes
	t.WaitMS += b.Took + b.LookupMS
	t.Starts += int64(b.Starts)
	t.StartupMS += b.StartupMS
}

func activity(rs []log.Record) Activity {
	var a activitySum
	calls := map[string]log.Call{}
	started := map[string]log.Command{}
	background := map[string]*ToolActivity{}
	type signature struct {
		toolKey
		input [sha256.Size]byte
	}
	seen := map[signature]bool{}
	for _, r := range rs {
		switch b := r.Body.(type) {
		case log.Input:
			a.notes(b.Notes, b.Skill)
		case log.Compact:
			a.MCPTokens += view.TextTokens(b.CatalogBytes)
		case log.Reply:
			for _, c := range b.Calls {
				calls[c.Call] = c
			}
		case log.Command:
			started[b.Call] = b
		case log.Result:
			c, ok := calls[b.Call]
			if !ok {
				continue
			}
			k, raw := identify(c, started[b.Call])
			t := a.tool(k)
			t.Calls++
			if sig := (signature{k, sha256.Sum256(raw)}); seen[sig] {
				t.Repeated++
			} else {
				seen[sig] = true
			}
			if b.How == log.HowRunning {
				background[b.Call] = t
			} else if b.Failed || b.How != log.HowEnded || b.Exit != nil && *b.Exit != 0 {
				t.Failed++
			}
			t.result(b)
			delete(calls, b.Call)
			delete(started, b.Call)
		case log.Ended:
			if t := background[b.Call]; t != nil {
				if b.How != log.HowEnded || b.Exit != nil && *b.Exit != 0 {
					t.Failed++
				}
				delete(background, b.Call)
			}
		default:
		}
	}
	return a.Activity
}

// A tool explanation never runs a tool. Only Command proves that Deshi
// dispatched one. No command or argument text leaves this calculation.
func identify(c log.Call, started log.Command) (toolKey, []byte) {
	if c.Tool == "" || c.Tool == log.Bash {
		return toolKey{kind: "bash"}, []byte(c.Command)
	}
	if c.Tool == log.ViewImage && started.Server == "" && started.Tool == log.ViewImage {
		return toolKey{kind: log.ViewImage}, c.Input
	}
	var q struct {
		Server, Tool string
		Arguments    json.RawMessage
	}
	if c.Tool != log.MCP || json.Unmarshal(c.Input, &q) != nil {
		return toolKey{kind: "rejected"}, c.Input
	}
	k := toolKey{"rejected", q.Server, q.Tool}
	args, given := notes.Arguments(q.Arguments)
	switch {
	case started.Server != "":
		k = toolKey{"call", started.Server, started.Tool}
	case q.Server == "":
		k.tool = ""
	case q.Tool == "":
		k.kind = "list"
	case !given:
		k.kind = "explain"
	}
	var compact bytes.Buffer
	if len(args) > 0 && json.Compact(&compact, args) == nil {
		return k, compact.Bytes()
	}
	return k, c.Input
}
