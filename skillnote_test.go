package deshi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/fake"
	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/skills"
)

const goneSkills = `<note kind="skills">No longer available: `

// listed is the first note on skills with these lines, as the model gets it.
func listedSkills(lines string) string {
	return `<note kind="skills">` + skillsText + "\n" + lines + "</note>"
}

func changedSkills(lines string) string {
	return `<note kind="skills">` + newSkillsText + "\n" + lines + "</note>"
}

func inPlace(place, lines string) string { return skillHeading(place) + "\n" + lines }

func TestSkillsNote(t *testing.T) {
	if strings.Contains(skillsText, "must") || !strings.Contains(skillsText, "when useful") {
		t.Fatal("automatic skills should be optional")
	}
	const near, far = "/bakery/.agents/skills", "/ida/.agents/skills"
	skill := func(place, name, about string) skills.Found {
		return skills.Found{
			Skill: skills.Skill{Name: name, Description: about, File: place + "/" + name + "/SKILL.md", Place: skills.Place{Folder: place}},
			State: place + about,
		}
	}
	proof, edited, mine, tidy := skill(near, "proof", "Checks."), skill(near, "proof", "Checks it all."), skill(far, "proof", "Checks."), skill(far, "tidy", "Tidies.")
	but := func(f skills.Found, change func(*skills.Found)) skills.Found {
		change(&f)
		return f
	}
	off := but(proof, func(f *skills.Found) { f.Off = true })
	broken := but(proof, func(f *skills.Found) { f.Err = errors.New("no fence") })
	away := but(proof, func(f *skills.Found) { f.Err, f.Away = errors.New("no disk"), true })
	user := but(proof, func(f *skills.Found) { f.OnlyUser = true })
	hidden := but(mine, func(f *skills.Found) { f.HiddenBy = proof.File })
	sees := func(found ...skills.Found) *skillsSeen { return &skillsSeen{found: found} }
	partly := func(found ...skills.Found) *skillsSeen { return &skillsSeen{found: found, away: true} }
	knows := func(found ...skills.Found) known {
		k := known{skills: map[string]string{}, rules: true}
		for _, f := range found {
			k.skills[f.Name] = f.State
		}
		return k
	}
	const checks, tidies = "- proof: Checks.", "- tidy: Tidies."
	for name, c := range map[string]struct {
		k    known
		seen *skillsSeen
		note string
		told string
	}{
		"nobody has looked":             {knows(proof), nil, "", ""},
		"there are none":                {known{}, sees(), "", ""},
		"none after a compaction":       {known{forgot: true}, sees(user), "", ""},
		"the first ones":                {known{}, sees(proof, tidy), listedSkills(inPlace(near, checks) + "\n" + inPlace(far, tidies)), "proof tidy"},
		"nothing is new":                {knows(proof, tidy), sees(proof, tidy), "", ""},
		"a new one":                     {knows(proof), sees(proof, tidy), changedSkills(inPlace(far, tidies)), "tidy"},
		"its text is another":           {knows(proof, tidy), sees(edited, tidy), changedSkills(inPlace(near, "- proof: Checks it all.")), "proof"},
		"its place is another":          {knows(proof), sees(mine), changedSkills(inPlace(far, checks)), "proof"},
		"another one of that name":      {knows(proof), sees(broken, mine), changedSkills(inPlace(far, checks)), "proof"},
		"one is gone":                   {knows(proof, tidy), sees(tidy), goneSkills + "proof</note>", "-proof"},
		"all are gone":                  {knows(proof, tidy), sees(), goneSkills + "proof, tidy</note>", "-proof -tidy"},
		"one is off":                    {knows(proof), sees(off, hidden), goneSkills + "proof</note>", "-proof"},
		"one is broken":                 {knows(proof), sees(broken), goneSkills + "proof</note>", "-proof"},
		"one is only for the user":      {knows(proof), sees(user), goneSkills + "proof</note>", "-proof"},
		"one goes and one comes":        {knows(proof), sees(tidy), changedSkills(inPlace(far, tidies) + "\nNo longer available: proof"), "-proof tidy"},
		"one can't be read now":         {knows(proof), partly(away), "", ""},
		"a place can't be read now":     {knows(proof, tidy), partly(tidy), "", ""},
		"nor can another one's":         {knows(proof, tidy), partly(off), goneSkills + "proof</note>", "-proof"},
		"after a compaction":            {known{forgot: true}, sees(proof), listedSkills(inPlace(near, checks) + "\n" + forgotText), "proof"},
		"new ones when all were gone":   {knows(), sees(tidy), changedSkills(inPlace(far, tidies)), "tidy"},
		"never known and not available": {known{}, sees(off, broken, user), "", ""},
	} {
		note, told := skillsNote(c.k, c.seen, maxSkillList)
		if note != c.note {
			t.Errorf("%s: got\n%s\nwant\n%s", name, note, c.note)
		}
		var names []string
		for skill, state := range told {
			if state == "" {
				skill = "-" + skill
			}
			names = append(names, skill)
		}
		slices.Sort(names)
		if got := strings.Join(names, " "); got != c.told {
			t.Errorf("%s: told is %q, not %q", name, got, c.told)
		}
		if c.k.skills == nil {
			c.k.skills = map[string]string{}
		}
		if (note == "") != (told == nil) {
			t.Errorf("%s: the log has %v", name, told)
		}
		c.k.hear(&log.Told{Skills: told})
		if again, _ := skillsNote(c.k, c.seen, maxSkillList); again != "" {
			t.Errorf("%s: told again is %s", name, again)
		}
	}
}

// What had no room is told once there is some, and only that.
func TestSkillsThatWait(t *testing.T) {
	const place = "/ida/.agents/skills"
	k := known{skills: map[string]string{}}
	seen := &skillsSeen{found: someSkills(place, 300, 250)}
	for i := range seen.found {
		seen.found[i].State = fmt.Sprint("s", i)
	}
	tell := func(limit int) string {
		t.Helper()
		note, told := skillsNote(k, seen, limit)
		k.hear(&log.Told{Skills: told})
		if most := limit + limit/4 + len(skillsText) + 100; len(note) > most {
			t.Errorf("the note has %d bytes, with a limit of %d", len(note), limit)
		}
		return note
	}
	first := tell(3000)
	n := len(k.skills)
	if want := fmt.Sprintf("%d more skills have no room here.", 300-n); n < 100 || n > 299 || !strings.Contains(first, want) {
		t.Errorf("with little room %d skills are told in %s", n, first)
	}
	if again := tell(3000); again != "" {
		t.Errorf("without more room it is told %s", again)
	}
	if second := tell(maxSkillList); len(k.skills) != 300 || strings.Count(second, "\n- ") != 300-n || strings.Contains(second, "no room") {
		t.Errorf("then %d are known, from %s", len(k.skills), second)
	}
	if again := tell(maxSkillList); again != "" {
		t.Errorf("then it is told %s", again)
	}

	// One that has no room any more can't be told as changed. So the model shall not go
	// on by what it knows of it, until there is room again.
	seen.found[299].State = "edited"
	if got := tell(3000); got != goneSkills+"loaf-299</note>" {
		t.Errorf("an edit without room is told as %s", got)
	}
	if again := tell(3000); again != "" {
		t.Errorf("then it is told %s", again)
	}
	if got := tell(maxSkillList); !strings.Contains(got, newSkillsText) || strings.Count(got, "\n- ") != 1 || k.skills["loaf-299"] != "edited" {
		t.Errorf("with room it is told %s", got)
	}

	// Of many that are gone some wait, and none for ever.
	seen.found = nil
	for range 300 {
		if tell(300) == "" {
			break
		}
	}
	if len(k.skills) != 0 {
		t.Errorf("%d are still known", len(k.skills))
	}
	if got := thatFit([]string{"a-very-long-name", "b"}, 3); len(got) != 1 {
		t.Errorf("with no room it names %q", got)
	}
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
	if len(got) != 3 || !strings.HasPrefix(got[1], goneSkills+"loaf-000, ") || !strings.HasPrefix(got[2], goneSkills) || !strings.HasSuffix(got[2], ", loaf-139</note>") {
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
			i := slices.IndexFunc(in.Notes, func(note string) bool { return strings.HasPrefix(note, `<note kind="skills">`) })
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
	mine, project := inPlace(own, "- tidy: Tidies."), inPlace(theirs, "- proof: Checks.")
	want := []string{"", listedSkills(project + "\n" + mine), "", changedSkills(project), goneSkills + "tidy</note>"}
	if got := c.skillNotes(); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n\n"), strings.Join(want, "\n\n"))
	}
	for _, e := range c.history() {
		if in, ok := e.Body.(Input); ok && in.Text == "Two" && (len(in.Notes) != 2 || !strings.HasPrefix(in.Notes[0], `<note kind="servers">`)) {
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
	if got := fork.skillNotes(); got[4] != goneSkills+"proof</note>" {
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
	if got := c.skillNotes(); got[1] != listedSkills(inPlace(own, "- tidy: Tidies.")) {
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
	list := inPlace(own, "- proof: Checks.\n- tidy: Tidies.\n") + forgotText
	if n := strings.Count(last, `kind=\"skills\"`); n != 1 || strings.Contains(last, "secret step") || !strings.Contains(last, `kind=\"summary\"`) {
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
	list := inPlace(own, "- tidy: Tidies.")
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
		if _, bare := lastCompact(with(nil, log.Session{}, log.Compact{}, c.in, log.Request{})); bare != c.bare {
			t.Errorf("%s: %v", name, bare)
		}
	}
}
