package view

import (
	"strings"

	"github.com/afrase/deshi/internal/log"
)

// Section is a piece of the context. Text omits raw provider data and images.
type Section struct {
	Record int64  `json:"record"`
	Kind   string `json:"kind"`
	Source string `json:"source,omitempty"`
	Tokens int64  `json:"tokens"`
	Text   string `json:"text,omitempty"`
}

type sections []Section

// Inspect follows the same path, omissions and replacement text as Build.
// It also works after an answer and while waiting for a tool result.
func Inspect(records []log.Record) (int64, []Section, error) {
	var parts sections
	if s, ok := sessionOf(records); ok {
		parts.text(1, "system", "", s.System)
		for _, tool := range s.Offered() {
			parts.text(1, "tools", tool.Name, tool.Description+"\n"+string(tool.Schema))
		}
	}
	b, err := buildWith(records, parts.visit)
	// Waiting for a result is valid for inspection. Build requires all
	// results before a new request can be sent.
	if err != nil {
		return 0, nil, err
	}
	total := b.tokens(records)
	parts.scale(total)
	return total, parts, nil
}

func (s *sections) text(n int64, kind, source, text string) {
	if text != "" {
		*s = append(*s, Section{Record: n, Kind: kind, Source: source, Text: text, Tokens: int64(len(text))})
	}
}

func (s *sections) visit(b *builder, r log.Record) {
	n := r.N
	switch v := r.Body.(type) {
	case log.Input:
		s.input(b, n, v, "user")
	case log.Compact:
		s.input(b, n, log.Input{Files: v.Files, Text: v.Text, Images: v.Images}, "summary")
	case log.Reply:
		if leftOut(v) {
			return
		}
		s.text(n, "assistant", "", v.Text)
		for _, c := range v.Calls {
			text := c.Command
			if len(c.Input) > 0 {
				text = string(c.Input)
			}
			s.text(n, "calls", c.Call, text)
		}
	case log.Result:
		if b.skipped[v.Call] {
			return
		}
		m := b.messages[len(b.messages)-1]
		s.text(n, "results", v.Call, m.Results[len(m.Results)-1].Text)
		s.images(n, b.pictures(n, v.Images))
	default:
	}
}

func (s *sections) input(b *builder, n int64, in log.Input, kind string) {
	parts := b.input(n, in)
	for i, text := range in.Notes {
		switch {
		case i == len(in.Notes)-1 && in.Skill != nil:
			s.text(n, "skill", in.Skill.File, text)
		case strings.HasPrefix(text, `<note kind="skills">`):
			s.text(n, "skills", "", text)
		case strings.HasPrefix(text, `<note kind="servers">`):
			s.text(n, "mcp", "", text)
		default:
			s.text(n, "notes", "", text)
		}
	}
	parts = parts[len(in.Notes):]
	for i, f := range in.Files {
		s.text(n, "instructions", f.Path, parts[i].Text)
	}
	parts = parts[len(in.Files):]
	s.images(n, parts[:len(in.Images)])
	if !blank(in.Text) {
		s.text(n, kind, "", in.Text)
	}
}

func (s *sections) images(n int64, parts []Part) {
	for _, p := range parts {
		if p.Image != nil {
			*s = append(*s, Section{Record: n, Kind: "images", Source: p.Image.File, Tokens: ImageTokens * tokenBytes})
		} else {
			s.text(n, "notes", "", p.Text)
		}
	}
}

// Scale byte weights to the same total the compactor uses, which may
// include a server count. Round cumulative weights so entries sum exactly.
func (s *sections) scale(tokens int64) {
	parts := *s
	var weight int64
	for _, p := range parts {
		weight += p.Tokens
	}
	var done, assigned int64
	for i, p := range parts {
		done += p.Tokens
		next := int64(float64(done) / float64(weight) * float64(tokens))
		parts[i].Tokens, assigned = next-assigned, next
	}
}
