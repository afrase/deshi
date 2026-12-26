package skills

import (
	"strings"
	"testing"
)

func TestMarks(t *testing.T) {
	const folder = "${CLAUDE_SKILL_DIR} in a skill stands for its file's folder."
	const command = "A command written as !`...` has not been run. Run it if you need its output."
	for text, want := range map[string][]string{
		"Run ${CLAUDE_SKILL_DIR}/sift.sh":      {folder},
		"Today: !`date`":                       {command},
		"!`date`":                              {command},
		"\t!`date`\nMore":                      {command},
		"Say hello!`x`, or !``, or ! `x`":      nil,
		"A shop's !`\n`":                       nil,
		"Bake $ARGUMENTS.":                     {"$ARGUMENTS"},
		"Bake $ARGUMENTS[0] and ${ARGUMENTS}":  {"$ARGUMENTS"},
		"Bake $ARGUMENTS_LEFT, $1 and $0":      nil,
		"":                                     nil,
		"$ARGUMENTS !`ls ${CLAUDE_SKILL_DIR}`": {folder, command, "$ARGUMENTS"},
	} {
		for name, words := range map[string]string{
			"": " in a skill stands for what the user wants done with it.", "proof": " in it stands for what the user wrote after /proof.",
		} {
			got := strings.Join(marksIn(text).Explained(name), "|")
			if want := strings.Replace(strings.Join(want, "|"), "$ARGUMENTS", "$ARGUMENTS"+words, 1); got != want {
				t.Errorf("%q for %q: got %q, want %q", text, name, got, want)
			}
		}
	}
}
