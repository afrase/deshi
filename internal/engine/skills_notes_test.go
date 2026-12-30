package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

const (
	skillsText    = "Read SKILL.md when useful. Paths are relative to its folder."
	newSkillsText = "New or changed skills."
	forgotText    = "Earlier skill text was compacted."
)
const goneSkills = "<skills>\nNo longer available: "

// listed is the first note on skills with these lines, as the model gets it.
func listedSkills(lines string) string {
	return "<skills>\n" + skillsText + "\n" + lines + "\n</skills>"
}

func changedSkills(lines string) string {
	return "<skills>\n" + newSkillsText + "\n" + lines + "\n</skills>"
}

func inPlace(place, lines string) string {
	return notes.ForBash(place) + "/NAME/SKILL.md:\n" + lines
}

// A description can be long or include the first line of the instructions.
// It belongs in the local list, not the prompt.
func TestSkillNamesWithoutDescriptions(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes)
	writeSkill(t, own, "proof", "---\ndescription: Check the recipe.\n---\nWeigh each loaf.")
	writeSkill(t, own, "tidy", "Sweep the floor.")
	c := b.create()
	c.asks("Bake")
	if got := c.skillNotes()[0]; got != listedSkills(inPlace(own, "- proof\n- tidy")) {
		t.Errorf("the list is %s", got)
	}
	for _, text := range []string{"Check the recipe.", "Weigh each loaf.", "Sweep the floor."} {
		if strings.Contains(string(b.last().Body), text) {
			t.Errorf("the request includes %q", text)
		}
	}
	c.closeAndCompare()
}

// The names of skills that are gone have a limit. The rest waits for the next message,
// and the user's words stay the last thing that a request has.
func TestManySkillsThatAreGone(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes, fake.Reply{fake.Command{Command: "echo on"}}, yes, yes)
	b.tellSize(32_000)
	for i := range 140 {
		writeSkill(t, own, fmt.Sprintf("loaf-%03d", i), "Bakes.")
	}
	c := b.create()
	c.asks("One")
	b.must(os.RemoveAll(own))
	c.asks("Two")
	c.asks("Three")
	got := c.skillNotes()
	if len(got) != 3 || !strings.HasPrefix(got[1], goneSkills+"loaf-000, ") || !strings.HasPrefix(got[2], goneSkills) || !strings.HasSuffix(got[2], ", loaf-139\n</skills>") {
		t.Errorf("it was told %q", got)
	}
	b.checkPrefixes()
}

// The sentences on marks are only there for the skills that the note names.
func TestTheMarksInTheListOfSkills(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, slices.Repeat([]fake.Step{yes}, 2)...)
	writeSkill(t, own, "proof", "Checks $ARGUMENTS with ${CLAUDE_SKILL_DIR}/check.")
	c := b.create()
	c.asks("One")
	writeSkill(t, own, "tidy", "Tidies up.\n\nToday: !`date`")
	c.asks("Two")
	notes := c.skillNotes()
	const folder, command, arguments = "${CLAUDE_SKILL_DIR} in a skill stands", "A command written as !`...` has not been run.", "$ARGUMENTS in a skill stands"
	if !strings.Contains(notes[0], skillsText+" "+folder) || !strings.Contains(notes[0], arguments) || strings.Contains(notes[0], command) {
		t.Errorf("the first is %s", notes[0])
	}
	if !strings.Contains(notes[1], newSkillsText+" "+command) || strings.Contains(notes[1], arguments) || strings.Contains(notes[1], folder) {
		t.Errorf("the second is %s", notes[1])
	}
}

// skillNotes gives the notes on skills of a chat, "" for a message without one.
func (c *chat) skillNotes() []string {
	var notes []string
	for _, e := range c.history() {
		if in, ok := e.Body.(Input); ok {
			i := slices.IndexFunc(in.Notes, func(note string) bool { return strings.HasPrefix(note, "<skills>\n") })
			if i < 0 {
				notes = append(notes, "")
			} else {
				notes = append(notes, in.Notes[i])
			}
		}
	}
	return notes
}

// Skills that come, change and go are told with the next message, and nothing that
// was sent before changes for it.
func TestSkillsChangeInAChat(t *testing.T) { both(t, testSkillsChangeInAChat) }

func testSkillsChangeInAChat(t *testing.T, over API) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, slices.Repeat([]fake.Step{yes}, 14)...)
	b.over(over)
	theirs := filepath.Join(linkless(t, b.folder), ".agents", "skills")
	c := b.create()
	c.asks("One")
	writeSkill(t, own, "tidy", "Tidies.")
	proof := writeSkill(t, theirs, "proof", "Checks.\n\nLook at step 3.")
	c.Serve(newOven(nil))
	c.asks("Two")
	c.asks("Three")
	b.must(os.WriteFile(proof, []byte("Checks.\n\nLook at step 4."), 0o600)) // only the text is another
	c.asks("Four")
	b.must(b.TurnSkill("tidy", false))
	c.asks("Five")
	mine, project := inPlace(own, "- tidy"), inPlace(theirs, "- proof")
	want := []string{"", listedSkills(project + "\n" + mine), "", changedSkills(project), goneSkills + "tidy\n</skills>"}
	if got := c.skillNotes(); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n\n"), strings.Join(want, "\n\n"))
	}
	for _, e := range c.history() {
		if in, ok := e.Body.(Input); ok && in.Text == "Two" && (len(in.Notes) != 2 || !strings.HasPrefix(in.Notes[0], "<mcp_servers>")) {
			t.Errorf("the notes are %q", in.Notes)
		}
	}
	b.checkPrefixes()

	// Who reads the chat again knows what it was told.
	b.must(c.Close(t.Context()))
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	c.Serve(newOven(nil))
	c.asks("Six")
	if got := c.skillNotes(); got[5] != "" {
		t.Errorf("opened again it was told %q", got[5])
	}
	b.checkPrefixes()

	// A rewind takes the last word on them away with it.
	b.must(b.TurnSkill("tidy", true))
	c.rewind(find(t, c.history(), says("Four")))
	c.asks("Four again")
	if got := c.skillNotes(); got[3] != changedSkills(project) {
		t.Errorf("after a rewind it was told %q", got[3])
	}
	// One to before the list.
	fork := c.fork(find(t, c.history(), says("Two")), "")
	fork.asks("Two again")
	if got := fork.skillNotes(); got[1] != listedSkills(project+"\n"+mine) {
		t.Errorf("without the list it was told %q", got[1])
	}
	// A fork in another folder doesn't have the project's.
	fork = c.fork(0, t.TempDir())
	fork.asks("And here?")
	if got := fork.skillNotes(); got[4] != goneSkills+"proof\n</skills>" {
		t.Errorf("in another folder it was told %q", got[4])
	}
}

// A chat that began before there were skills gets the list too.
func TestAnOldChatGetsTheSkills(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes)
	writeSkill(t, own, "tidy", "Tidies.")
	c := b.written(log.Turn{Turn: 1}, log.Input{Text: "Bake"}, log.Reply{Stop: log.StopEnd, Text: "Baked."}, log.End{Turn: 1, How: log.EndDone})
	c.asks("And now?")
	if got := c.skillNotes(); got[1] != listedSkills(inPlace(own, "- tidy")) {
		t.Errorf("it was told %q", got)
	}
}

// What can't be read now isn't gone. The log of the harness says why.
func TestSkillsOnADiskThatIsAway(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes, yes, yes)
	disk := t.TempDir()
	writeSkill(t, filepath.Join(disk, "skills"), "tidy", "Tidies.")
	b.must(os.MkdirAll(filepath.Dir(own), 0o700))
	b.must(os.Symlink(filepath.Join(disk, "skills"), own))
	c := b.create()
	c.asks("One")
	b.must(os.Rename(filepath.Join(disk, "skills"), filepath.Join(disk, "away")))
	c.asks("Two")
	b.must(os.Rename(filepath.Join(disk, "away"), filepath.Join(disk, "skills")))
	b.must(os.WriteFile(filepath.Join(b.config.Home, "skills.json"), []byte("{"), 0o600))
	c.asks("Three")
	if got := c.skillNotes(); got[0] == "" || got[1] != "" || got[2] != "" {
		t.Errorf("it was told %q", got)
	}
	diary := b.diary.String()
	if !strings.Contains(diary, "a link to nothing") || strings.Count(diary, "not all skills could be read") != 2 {
		t.Errorf("the log of the harness has\n%s", diary)
	}
}

// The model reads a skill, and in the same turn the chat is made shorter. The next
// request has the list again, once, and says that the text of the skill is gone.
func TestSkillsAfterACompactionInATurn(t *testing.T) {
	own := homeWithSkills(t)
	tooLarge := fake.HTTPError{Status: 413, Body: "too large"}
	b := newBakery(t, nil, yes)
	writeSkill(t, own, "tidy", "Tidies.")
	c := b.create()
	c.asks("Bake")
	proof := writeSkill(t, own, "proof", "Checks.\n\nThe secret step.")
	b.server.Add(fake.Reply{fake.Command{Command: "cat " + proof}}, tooLarge, tooLarge, fake.Reply{fake.Command{Command: "echo on"}}, yes)
	c.asks("Clean")
	posts := b.posts()
	last := string(posts[len(posts)-1].Body)
	list := inPlace(own, "- proof\n- tidy\n") + forgotText
	if n := strings.Count(last, "<skills>"); n != 1 || strings.Contains(last, "secret step") || !strings.Contains(last, "<summary>") {
		t.Errorf("the model gets %d notes in %s", n, last)
	}
	if notes := c.skillNotes(); notes[len(notes)-1] != listedSkills(list) {
		t.Errorf("the last note is %q", notes[len(notes)-1])
	}
	if got := compactions(c.closeAndCompare()); len(got) != 1 {
		t.Errorf("it was made shorter %d times", len(got))
	}
}

// After a compaction by the user the next message has the list.
func TestSkillsAfterACompaction(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, yes, fake.Reply{fake.Text("So far.")}, yes, yes)
	writeSkill(t, own, "tidy", "Tidies.")
	c := b.create()
	c.asks("Bake")
	c.compact("", false)
	c.ends(2)
	if last := string(b.last().Body); !strings.Contains(last, "if you follow a skill, its file and the step you are at") {
		t.Errorf("the summary was asked for with %s", last)
	}
	c.asks("And now?")
	c.asks("And then?")
	list := inPlace(own, "- tidy")
	if got, want := c.skillNotes(), []string{listedSkills(list), listedSkills(list + "\n" + forgotText), ""}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if got := compactions(c.history()); len(got) != 1 || strings.Contains(got[0].Text, "tidy") {
		t.Errorf("the compaction is %+v", got)
	}
}

// Nothing was said since a compaction if only the lists came after it.
func TestTheListsAreNothingSaid(t *testing.T) {
	servers, skills := map[string]*log.Server{"oven": nil}, map[string]string{"proof": "1c07"}
	for name, c := range map[string]struct {
		in   log.Input
		bare bool
	}{
		"skills":            {log.Input{Notes: []string{"a"}, Told: &log.Told{Skills: skills}}, true},
		"both":              {log.Input{Notes: []string{"a", "b"}, Told: &log.Told{Servers: servers, Skills: skills}}, true},
		"an end of one too": {log.Input{Notes: []string{"a", "b"}, Told: &log.Told{Skills: skills, Ended: []string{"c1"}}}, false},
		"a host's note":     {log.Input{Notes: []string{"a"}}, false},
		"words":             {log.Input{Text: "Bake", Notes: []string{"a"}, Told: &log.Told{Skills: skills}}, false},
		"an image":          {log.Input{Images: []log.Image{{}}, Notes: []string{"a"}, Told: &log.Told{Skills: skills}}, false},
	} {
		if _, bare := lastCompact(view.With(nil, log.Session{}, log.Compact{}, c.in, log.Request{})); bare != c.bare {
			t.Errorf("%s: %v", name, bare)
		}
	}
}
