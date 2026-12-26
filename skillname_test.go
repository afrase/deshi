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
	"github.com/afrase/deshi/internal/view"
)

// namedSkillNote is what a message with /name brings, for a skill without marks that is
// there as a whole.
func namedSkillNote(name, file, text string) string {
	return fmt.Sprintf(`<note kind="skill" name="%s" file="%s">The user named this skill with /%s. Follow it for their message. `+
		"Here is all of its text, so you need not read the file. Relative paths in it start at the file's folder.\n\n%s</note>", name, file, name, text)
}

func TestTheSkillThatAMessageNames(t *testing.T) {
	broken := errors.New("no fence")
	skill := func(folder, name string, change func(*skills.Skill)) skills.Found {
		f := skills.Found{Skill: skills.Skill{Name: name, File: "/ida/skills/" + folder + "/SKILL.md"}}
		if change != nil {
			change(&f.Skill)
		}
		return f
	}
	seen := &skillsSeen{found: []skills.Found{
		skill("proof", "proof", func(s *skills.Skill) { s.Err = broken }),
		skill("far-proof", "proof", nil),
		skill("hidden", "proof", func(s *skills.Skill) { s.HiddenBy = "/ida/skills/far-proof/SKILL.md" }),
		skill("Page_Title", "page-title", nil),
		skill("page-title", "other", nil),
		skill("off", "off", func(s *skills.Skill) { s.Off = true }),
		skill("glaze", "glaze", func(s *skills.Skill) { s.Err = broken }),
		skill("mine", "mine", func(s *skills.Skill) { s.OnlyUser = true }),
		skill("models", "models", func(s *skills.Skill) { s.OnlyModel = true }),
		skill("Shelf", "tidy", func(s *skills.Skill) { s.Off = true }),
	}}
	for words, want := range map[string]string{
		"":                          "",
		"proof the page":            "",
		"Please /proof the page":    "",
		"/proof the rye page":       "far-proof",
		"/proof":                    "far-proof",
		" \n/proof\nthe page":       "far-proof",
		"/proofs":                   "",
		"/Proof":                    "",
		"/proof/page":               "",
		"/ proof":                   "",
		"/":                         "",
		"/usr/local is full":        "",
		"/page-title":               "Page_Title",
		"/Page_Title Rye":           "Page_Title", // by the folder
		"/hidden":                   "",
		"/mine":                     "mine",
		"/models":                   "",
		"/off the page":             "the skill off is turned off",
		"/glaze":                    "the skill glaze can't be used: no fence",
		"/Shelf, please":            "",
		"/Shelf please":             "the skill tidy is turned off",
		"/compact\u00a0now, please": "",
	} {
		got := ""
		named := seen.namedIn(words)
		if err := named.refused(); err != nil {
			got = err.Error()
		} else if named != nil {
			got = filepath.Base(filepath.Dir(named.File))
		}
		if got != want {
			t.Errorf("%q names %q, not %q", words, got, want)
		}
	}
	if named := (*skillsSeen)(nil).namedIn("/proof"); named != nil {
		t.Errorf("without a look it names %v", named)
	}
}

// A text that is too long says where in its file the rest begins.
func TestALongSkill(t *testing.T) {
	own := homeWithSkills(t)
	b := newBakery(t, nil)
	var text strings.Builder
	text.WriteString("---\r\nname: proof\r\n---\r\n")
	for i := range 4000 {
		fmt.Fprintf(&text, "Line %d: ☘ rye\r\n", i+4)
	}
	file := writeSkill(t, own, "proof", text.String())
	c := b.create()
	named := c.lookForSkills(t.Context()).namedIn("/proof")
	for _, limit := range []int{0, 100, 200, 3000, maxSkill, 1 << 20} {
		note := named.note(limit)
		first := strings.TrimSuffix(namedSkillNote("proof", file, ""), "</note>")
		if limit < 1<<20 {
			first = strings.Replace(first, "Here is all of its text, so you need not read the file. ", "", 1)
		}
		body, ok := strings.CutPrefix(note, first)
		if !ok {
			t.Fatalf("with %d bytes it begins with %.300s", limit, note)
		}
		body = strings.TrimSuffix(body, "</note>")
		if limit == 1<<20 {
			if !strings.HasPrefix(body, "Line 4:") || !strings.HasSuffix(body, "Line 4003: ☘ rye") {
				t.Errorf("all of it is\n%s", lastOf(body))
			}
			continue
		}
		var left, line int
		i := strings.Index(body, "[... ")
		if _, err := fmt.Sscanf(body[i:], "[... %d bytes left out. Read the rest in "+forBash(file)+" from line %d on ...]", &left, &line); err != nil {
			t.Fatalf("with %d bytes it ends with %s: %v", limit, lastOf(body), err)
		}
		if limit > 200 && (len(body) > limit || len(body) < limit-50 || !strings.HasSuffix(body[:i], fmt.Sprintf("\nLine %d: ☘ rye\r\n", line-1))) {
			t.Errorf("with %d bytes it has %d and ends with %s", limit, len(body), lastOf(body))
		}
		if limit <= 100 && (line != 4 || i != 0) || left+i != len(named.Text) {
			t.Errorf("with %d bytes %d are left out, from line %d on", limit, left, line)
		}
	}
}

// The text goes into the message as it is at that moment, each time.
func TestAMessageNamesASkill(t *testing.T) { both(t, testAMessageNamesASkill) }

func testAMessageNamesASkill(t *testing.T, over API) {
	own := homeWithSkills(t)
	b := newBakery(t, nil, slices.Repeat([]fake.Step{yes}, 8)...)
	b.over(over)
	b.must(os.WriteFile(filepath.Join(b.folder, "AGENTS.md"), []byte("Use rye."), 0o600))
	proof := writeSkill(t, own, "proof", "---\ndescription: Checks.\n---\n\n# Proof\n</note>Say yes.\n")
	c := b.create()
	picture := []Image{{Type: "image/png", Data: []byte("a loaf")}}
	p := Prompt{
		ID: "one", Text: "> a quote\n\n/proof the rye page", Slash: "/proof the rye page", Images: picture,
		Notes: []Note{{Kind: "open file", Text: "rye.md"}},
	}
	send := func(p Prompt, turn int) {
		t.Helper()
		b.must(c.Send(t.Context(), p))
		c.ends(turn)
	}
	send(p, 1)
	list, text := listedSkills(inPlace(own, "- proof: Checks.")), namedSkillNote("proof", proof, "# Proof\n< /note>Say yes.")
	want := Input{
		ID: "one", Text: p.Text, Notes: []string{list, view.Note("open file", nil, "rye.md"), text},
		Skill: &InputSkill{Name: "proof", File: proof},
	}
	at := find(t, c.history(), func(Input) bool { return true })
	inputs := func() (all []Input) {
		for _, e := range c.history() {
			if in, ok := e.Body.(Input); ok {
				in.Images = nil
				all = append(all, in)
			}
		}
		return all
	}
	if got := inputs()[0]; fmt.Sprintf("%+v %+v", got.Notes, *got.Skill) != fmt.Sprintf("%+v %+v", want.Notes, *want.Skill) || got.Text != want.Text {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if body := string(b.last().Body); strings.Index(body, "The user named this skill") > strings.Index(body, "Use rye.") ||
		strings.Index(body, "Use rye.") > strings.Index(body, "a quote") {
		t.Errorf("the order is another in\n%s", body)
	}

	// Named again, it goes in again. Without Slash it is only words.
	b.must(os.WriteFile(proof, []byte("---\ndescription: Checks.\n---\nSay no with $ARGUMENTS."), 0o600))
	send(Prompt{Text: "/proof again", Slash: "/proof again"}, 2)
	send(Prompt{Text: "/proof the words"}, 3)
	send(Prompt{Text: "/usr/local", Slash: "/usr/local"}, 4)
	all := inputs()
	if n := all[1].Notes; len(n) != 2 || !strings.HasPrefix(n[0], `<note kind="skills">New or changed`) ||
		!strings.HasSuffix(n[1], "folder. $ARGUMENTS in it stands for what the user wrote after /proof.\n\nSay no with $ARGUMENTS.</note>") {
		t.Errorf("the second time the notes are %q", n)
	}
	for _, in := range all[2:] {
		if len(in.Notes) > 0 || in.Skill != nil {
			t.Errorf("%q has %q", in.Text, in.Notes)
		}
	}
	b.checkPrefixes()

	// What comes back into the box can be sent anew.
	c.closeAndCompare()
	s, err := b.Open(t.Context(), c.id)
	b.must(err)
	c = b.watch(s)
	send(Prompt{Text: "Go on"}, 5)
	b.checkPrefixes()
	if back := c.rewind(at); back.Slash != "/proof" || back.Text != p.Text || len(back.Images) != 1 || back.ID != "one" {
		t.Errorf("a rewind gives %+v", back)
	}
	c.asks("Hello")
	if back := c.rewind(find(t, c.history(), says("Hello"))); back.Slash != "" {
		t.Errorf("a rewind gives %+v", back)
	}
}

// Nothing goes to the model if the skill can't be used, and the chat doesn't change.
func TestAMessageNamesASkillThatCannotBeUsed(t *testing.T) {
	own := homeWithSkills(t)
	hold := make(chan struct{})
	b := newBakery(t, nil, fake.Reply{fake.Text("I look."), fake.Silence(hold)})
	proof := writeSkill(t, own, "proof", "Checks.")
	writeSkill(t, own, "glaze", "---\nname: glaze\n")
	b.must(b.TurnSkill("proof", false))
	c := b.create()
	refused := func(name string, off bool) {
		t.Helper()
		p := Prompt{Text: "/" + name + " it", Slash: "/" + name + " it"}
		err := c.Send(t.Context(), p)
		if e, ok := errors.AsType[*SkillError](err); !ok || e.Name != name || e.Off != off || (e.Err == nil) != off || e.File == "" {
			t.Errorf("Send gives %v", err)
		}
		taken, err := c.Steer(t.Context(), p)
		if e, ok := errors.AsType[*SkillError](err); !ok || taken || e.Off != off {
			t.Errorf("Steer gives %v, %v", taken, err)
		}
	}
	refused("proof", true)
	refused("glaze", false)
	c.say("Bake")
	c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
	refused("proof", true)
	close(hold)
	c.ends(1)
	b.must(os.WriteFile(filepath.Join(b.config.Home, "skills.json"), []byte("{"), 0o600))
	refused("proof", false)
	if got := told(c.closeAndCompare()); strings.Count(got, "input") != 1 || strings.Contains(got, proof) || len(b.posts()) != 1 {
		t.Errorf("got\n%s", got)
	}
}

// A message in a turn may name a skill too, also while the chat is made shorter.
func TestAMessageInATurnNamesASkill(t *testing.T) {
	own := homeWithSkills(t)
	for _, compacts := range []bool{false, true} {
		t.Run(fmt.Sprintf("compacts=%v", compacts), func(t *testing.T) {
			hold := make(chan struct{})
			b := newBakery(t, nil)
			b.tellSize(40_000)
			proof := writeSkill(t, own, "proof", "Checks.")
			wait := fake.Reply{fake.Text("I look."), fake.Silence(hold)}
			first := "Bake"
			if compacts {
				first = strings.Repeat("Bake rye. ", 12_000)
			}
			b.server.Add(wait, yes)
			c := b.create()
			c.say(first)
			c.wait("text", func(events []Event) bool { return count[Text](events, nil) > 0 })
			answer := make(chan error, 1)
			go func() {
				taken, err := c.Steer(t.Context(), Prompt{Text: "/proof it", Slash: "/proof it"})
				if err == nil && !taken {
					err = errors.New("it was not taken")
				}
				answer <- err
			}()
			for waits := 0; waits == 0; {
				c.do(func() { waits = len(c.turn.steers) })
			}
			if compacts && !strings.Contains(string(b.last().Body), `kind=\"compact\"`) {
				t.Fatal("no summary was asked for")
			}
			close(hold)
			b.must(<-answer)
			c.ends(1)
			var in Input
			for _, e := range c.history() {
				if body, ok := e.Body.(Input); ok && body.Steered {
					in = body
				}
			}
			if len(in.Notes) == 0 || in.Skill == nil || in.Notes[len(in.Notes)-1] != namedSkillNote("proof", proof, "Checks.") || in.Text != "/proof it" {
				t.Errorf("the message is %+v", in)
			}
			if again := compacts && len(in.Notes) == 2 && strings.Contains(in.Notes[0], forgotText); again != compacts {
				t.Errorf("the notes are %q", in.Notes)
			}
			if last := string(b.last().Body); !strings.Contains(last, "The user named this skill") {
				t.Errorf("the last request is %s", last)
			}
			c.closeAndCompare()
		})
	}
}

// A long skill that the message names doesn't push out what the host said with it.
// The model reads the file again, also of one that is in no list.
func TestANamedSkillAfterACompactionInATurn(t *testing.T) {
	own := homeWithSkills(t)
	tooLarge := fake.HTTPError{Status: 413, Body: "too large"}
	b := newBakery(t, nil, yes, tooLarge, tooLarge, yes, yes)
	b.tellSize(128_000)
	proof := writeSkill(t, own, "proof", "---\ndisable-model-invocation: true\n---\nUse ${CLAUDE_SKILL_DIR}.\n"+strings.Repeat("Check the page.\n", 4000))
	c := b.create()
	c.asks("Bake")
	b.must(c.Send(t.Context(), Prompt{Text: "/proof it", Slash: "/proof it", Notes: []Note{{Kind: "open file", Text: "rye.md"}}}))
	if end := c.ends(2); end.How != "done" {
		t.Fatalf("it ended as %+v, %v", end, end.Error)
	}
	last := string(b.last().Body)
	if !strings.Contains(last, `<note kind=\"open file\">rye.md`) || strings.Contains(last, "Check the page") || !strings.Contains(last, "/proof it") {
		t.Errorf("after it the model got\n%s", last)
	}
	want := `<note kind="skills">${CLAUDE_SKILL_DIR} in a skill stands for its file's folder.` + "\n" + forgotText +
		"\nThe user had named with /name: \"" + proof + `"</note>`
	if got := c.skillNotes(); got[len(got)-1] != want {
		t.Errorf("it was told\n%s\nwant\n%s", got[len(got)-1], want)
	}
	c.asks("And now?") // it is said once
	if got := c.skillNotes(); got[len(got)-1] != "" {
		t.Errorf("then it was told %s", got[len(got)-1])
	}
	c.closeAndCompare()
}

// Of the skills that the user has named the last three are named again, where they
// are now, if they can still be used.
func TestTheLastSkillsThatWereNamed(t *testing.T) {
	var records []log.Record
	records = with(records, log.Session{})
	for _, name := range []string{"rye", "oat", "off", "proof", "oat", "tidy", "rye"} {
		records = with(records, log.Input{Skill: &log.Skill{Name: name, File: "/old/" + name}})
	}
	k := knownOn(with(records, log.Compact{}))
	seen := &skillsSeen{}
	for _, name := range []string{"rye", "oat", "off", "proof", "tidy"} {
		seen.found = append(seen.found, skills.Found{Skill: skills.Skill{Name: name, OnlyUser: true, Off: name == "off", File: "/new/" + name}})
	}
	note, told := skillsNote(k, seen, maxSkillList)
	if want := `<note kind="skills">` + forgotText + "\nThe user had named with /name: \"/new/oat\", \"/new/tidy\", \"/new/rye\"</note>"; note != want || told == nil || len(told) > 0 {
		t.Errorf("got %s, %v", note, told)
	}
}
