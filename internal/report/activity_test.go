package report

import (
	"encoding/json"
	"testing"

	"github.com/afrase/deshi/internal/log"
)

func TestActivityIgnoresOldSkillReads(t *testing.T) {
	var result log.Result
	err := json.Unmarshal([]byte(`{"call":"c1","how":"ended","text":"Flour.","read_skill":{"name":"proof","file":"proof/SKILL.md"}}`), &result)
	if err != nil {
		t.Fatal(err)
	}
	a := activity([]log.Record{
		{Body: log.Input{Skill: &log.Skill{Name: "proof", File: "proof/SKILL.md"}, Notes: []string{"Bake."}}},
		{Body: log.Reply{Calls: []log.Call{{Call: "c1", Tool: log.Bash, Command: "cat proof/SKILL.md"}}}},
		{Body: result},
	})
	if len(a.Skills) != 1 || a.Skills[0].Loads != 1 || a.Skills[0].Tokens != 2 || len(a.Tools) != 1 || a.Tools[0].ResultTokens != 2 {
		t.Fatal("only the explicit load should contribute to skill tokens")
	}
}
