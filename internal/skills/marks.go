package skills

import (
	"regexp"
	"strings"
)

// Marks says which marks of another agent a skill has in its file. That one fills
// them in, and here nobody does. So the model is told what they stand for.
type Marks uint8

const (
	markFolder    Marks = 1 << iota // ${CLAUDE_SKILL_DIR}
	markCommand                     // !`command`
	markArguments                   // $ARGUMENTS
)

var (
	commandForm   = regexp.MustCompile("(?m)(?:^|\\s)!`[^`\n]+`")
	argumentsForm = regexp.MustCompile(`\$ARGUMENTS\b`)
)

func marksIn(file string) Marks {
	var m Marks
	if strings.Contains(file, "${CLAUDE_SKILL_DIR}") {
		m |= markFolder
	}
	if commandForm.MatchString(file) {
		m |= markCommand
	}
	if argumentsForm.MatchString(file) {
		m |= markArguments
	}
	return m
}

// Explained gives a sentence for each of the marks. name is the skill that the user
// has named, or "" if the sentences are for any number of skills.
func (m Marks) Explained(name string) []string {
	var all []string
	if m&markFolder != 0 {
		all = append(all, "${CLAUDE_SKILL_DIR} in a skill stands for its file's folder.")
	}
	if m&markCommand != 0 {
		all = append(all, "A command written as !`...` has not been run. Run it if you need its output.")
	}
	switch {
	case m&markArguments == 0:
	case name == "":
		all = append(all, "$ARGUMENTS in a skill stands for what the user wants done with it.")
	default:
		all = append(all, "$ARGUMENTS in it stands for what the user wrote after /"+name+".")
	}
	return all
}
