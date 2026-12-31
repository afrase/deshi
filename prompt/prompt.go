// Package prompt checks and fills in Go text templates for new deshi chats.
package prompt

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"text/template"
	"text/template/parse"
)

// Data is all a template can see. Keep it to plain values: a template can
// print the whole struct and call any exported method.
type Data struct {
	ModelID, ModelName            string // initial model and its display name (ID if unnamed); empty without a pick
	ContextWindow                 int64  // initial limit in tokens, including overrides; 0 if unknown
	PruneContext                  bool   // host's pruning setting at creation
	Folder, FolderName            string // where commands run, and its last component
	ProjectRoot, ProjectName      string // nearest folder with a .git, else Folder, and its last component
	InGit                         bool   // a .git was found
	System, OS, Arch              string // as in "macOS (arm64)", "darwin", "arm64"
	Date, Time, Weekday, TimeZone string // local at chat creation, as in "2026-12-25", "10:30:00", "Friday", "UTC"
	Program                       string // the host's name
}

// Check checks the syntax and field names without running the template. An
// expression that depends on the data can still fail when the chat begins.
func Check(text string) error {
	_, err := compile(text, nil)
	return err
}

// Render expands a trusted user's template, never a project's text.
func Render(text string, data Data) (string, error) {
	return render(text, data, nil)
}

// System is Render for the first part of the prompt, where older templates
// also have three single-brace placeholders. Replace those only in literal
// text, never in an action or in a value such as the folder's name.
func System(text string, data Data) (string, error) {
	return render(text, data, strings.NewReplacer("{folder}", data.Folder, "{system}", data.System, "{date}", data.Date))
}

func render(text string, data Data, old *strings.Replacer) (string, error) {
	t, err := compile(text, old)
	if err != nil {
		return "", err
	}
	var out result
	if err := t.Execute(&out, data); err != nil {
		if errors.Is(err, errLong) {
			return "", errLong
		}
		return "", problem(err, "cannot evaluate the expression")
	}
	return out.text.String(), nil
}

// Limit the result before it goes into the log and every model request.
var errLong = errors.New("the expanded Go template is over 256 KiB")

type result struct{ text strings.Builder }

func (r *result) Write(p []byte) (int, error) {
	if len(p) > (256<<10)-r.text.Len() {
		return 0, errLong
	}
	return r.text.Write(p)
}

// Template errors quote arbitrary parts of the prompt. Keep only the line.
func problem(err error, why string) error {
	var line int
	if _, e := fmt.Sscanf(err.Error(), "template: prompt:%d:", &line); e == nil {
		return fmt.Errorf("Go template, line %d: %s", line, why)
	}
	return fmt.Errorf("Go template: %s", why)
}

func compile(text string, old *strings.Replacer) (*template.Template, error) {
	t, err := template.New("prompt").Parse(text)
	if err != nil {
		return nil, problem(err, "check the syntax between {{ and }}")
	}
	if len(t.Templates()) != 1 {
		return nil, errors.New("a prompt cannot define other templates")
	}
	if err := checkList(t.Root, old); err != nil {
		return nil, err
	}
	return t, nil
}

// Check both arms, even the ones this chat won't take. There are no lists
// in Data. Don't let a loop or recursive template stall the host process.
func checkList(list *parse.ListNode, old *strings.Replacer) error {
	if list == nil {
		return nil
	}
	for _, node := range list.Nodes {
		var err error
		switch n := node.(type) {
		case *parse.TextNode:
			if old != nil {
				n.Text = []byte(old.Replace(string(n.Text)))
			}
		case *parse.ActionNode:
			err = checkPipe(n.Pipe)
		case *parse.IfNode:
			err = checkBranch(n.BranchNode, old)
		case *parse.WithNode:
			err = checkBranch(n.BranchNode, old)
		default:
			return errors.New("a prompt cannot use range or call another template")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func checkBranch(n parse.BranchNode, old *strings.Replacer) error {
	if err := checkPipe(n.Pipe); err != nil {
		return err
	}
	if err := checkList(n.List, old); err != nil {
		return err
	}
	return checkList(n.ElseList, old)
}

func checkPipe(pipe *parse.PipeNode) error {
	for _, cmd := range pipe.Cmds {
		for _, arg := range cmd.Args {
			if err := checkArg(arg, pipe.Line); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkArg(arg parse.Node, line int) error {
	var fields []string
	switch n := arg.(type) {
	case *parse.PipeNode:
		return checkPipe(n)
	case *parse.FieldNode:
		fields = n.Ident
	case *parse.ChainNode:
		if err := checkArg(n.Node, line); err != nil {
			return err
		}
		fields = n.Field
	case *parse.VariableNode:
		fields = n.Ident[1:]
	}
	if len(fields) > 0 {
		if _, ok := reflect.TypeFor[Data]().FieldByName(fields[0]); !ok || len(fields) > 1 {
			return fmt.Errorf("Go template, line %d: unknown field", line)
		}
	}
	return nil
}
