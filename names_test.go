package deshi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// brands are names of model families, and of those who make or serve them.
var brands = regexp.MustCompile(`(?i)gpt|claude|gemini|gemma|llama|mistral|deepseek|qwen|grok|kimi|\bo[1-9]\b|openai|anthropic|openrouter|azure|bedrock|groq`)

// What a model can do and where it is comes from its server or the user. A name in
// the code would be the beginning of a list that is soon wrong.
func TestTheCodeNamesNoModel(t *testing.T) {
	// The address that a file of an older version left out, the header that the
	// Messages API demands, the project's own file of instructions, the folder with the
	// skills of many projects and the variable by which those find theirs, the variable by
	// which the servers of a project's .mcp.json find its folder, and three packages by which
	// the public list of models says over which API a provider is asked. They say
	// nothing of any model, and the list has no other word for it.
	allowed := strings.NewReplacer(
		"https://api.anthropic.com", "", "Anthropic-Version", "", "anthropic-version", "", "CLAUDE.md", "", "CLAUDE_PROJECT_DIR", "",
		"CLAUDE_SKILL_DIR", "",
		"@ai-sdk/anthropic", "", "@ai-sdk/openai", "", "@ai-sdk/azure", "",
	)
	// The sign-in with one service names it, and only here. A model is still not to be
	// named there. Anywhere else the name would be the sign-in leaking into the rest.
	service := strings.NewReplacer("ChatGPT", "", "chatgpt", "", "OpenAI", "", "openai.com", "")
	ofService := map[string]bool{"internal/engine/chatgpt.go": true, "cmd/deshi/chatgpt.go": true, "cmd/deshi/main.go": true}
	files := 0
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata"):
			return filepath.SkipDir
		case d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go"):
			return nil
		}
		files++
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if _, ok := n.(*ast.ImportSpec); ok {
				return false
			}
			literal, ok := n.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(literal.Value)
			if where := filepath.ToSlash(path); ofService[where] || strings.HasPrefix(where, "internal/chatgpt/") {
				text = service.Replace(text)
			}
			if err != nil || brands.MatchString(allowed.Replace(text)) {
				t.Errorf("%s: %s, %v", set.Position(literal.Pos()), literal.Value, err)
			}
			return true
		})
		return nil
	})
	if err != nil || files < 50 {
		t.Errorf("%d files were read, %v", files, err)
	}
}
