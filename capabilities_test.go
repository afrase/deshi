package deshi

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCapabilities(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes)
	writeSkill(t, own, "glaze", "Shadowed.")
	writeSkill(t, own, "proof", "---\ndescription: Test a loaf.\ndisable-model-invocation: true\n---\nPrivate body.")
	project := filepath.Join(b.folder, ".agents", "skills")
	writeSkill(t, project, "glaze", "---\ndescription: Brush it.\n---\nPrivate body.")
	b.must(b.SaveMCPServer(MCPServer{Name: "shelf", Kind: MCPLocal, Command: "unused-command", Args: []string{"private-option"}}))
	c := b.create()
	c.Serve(newOven(nil))
	c.asks("Bake")
	report, err := c.Capabilities(t.Context(), 0)
	b.must(err)
	if report.Incomplete || len(report.Native) < 2 || len(report.Skills) != 3 || len(report.Servers) != 2 {
		t.Fatal("inventory incomplete")
	}
	if v := report.Skills; v[0].Display != "whole" || v[0].Scope != "project" || v[1].State != "shadowed" || v[1].HiddenBy != v[0].File || v[2].State != "manual" || v[2].Display != "unlisted" {
		t.Fatal("incorrect skill visibility")
	}
	if v := report.Servers; v[0].Display != "signatures" || len(v[0].Tools) != 2 || v[1].State != "not checked" || v[1].Display != "server" {
		t.Fatalf("incorrect MCP visibility %+v", v)
	}
	data, err := json.Marshal(report)
	b.must(err)
	for _, secret := range []string{"unused-command", "private-option", "Private body."} {
		if strings.Contains(string(data), secret) {
			t.Fatal("leaked settings or skill text")
		}
	}
	writeSkill(t, project, "glaze", "New version.")
	now, err := c.Capabilities(t.Context(), report.At)
	b.must(err)
	if now.Skills[0].Display != "changed" {
		t.Error("missed changed definition")
	}
	if _, err := c.Capabilities(t.Context(), report.At+1); err == nil {
		t.Error("accepted nonexistent record")
	}
}
