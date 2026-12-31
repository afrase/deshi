package notes

import (
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/skills"
)

// someSkills gives n skills of a place whose descriptions have so many characters.
func someSkills(folder string, n, about int) []skills.Found {
	all := make([]skills.Found, n)
	for i := range all {
		name := fmt.Sprintf("loaf-%03d", i)
		all[i].Skill = skills.Skill{
			Name: name, Description: strings.Repeat("r", about), File: folder + "/" + name + "/SKILL.md", Place: skills.Place{Folder: folder},
		}
	}
	return all
}

// whole is the list as a note has it.
func (l SkillList) whole() string { return Joined("\n", underPlaces(l.Lines), l.more) }

// counted says how many skills of a place are told in which way, as "whole 10".
func (l SkillList) counted(folder string) string {
	ways := map[string]int{}
	for _, line := range l.Lines {
		if line.Place.Folder == folder {
			ways[cmp.Or(line.Told, "none")]++
		}
	}
	var all []string
	for _, way := range slices.Sorted(maps.Keys(ways)) {
		all = append(all, fmt.Sprint(way, " ", ways[way]))
	}
	return strings.Join(all, ", ")
}

func TestTheListOfSkills(t *testing.T) {
	place := skills.Place{Folder: "/ida/bakery/.agents/skills"}
	own := skills.Place{Folder: `/ida/"own"/skills`}
	found := []skills.Found{
		{Skill: skills.Skill{Name: "proof", Description: "Checks a page.", File: place.Folder + "/proof/SKILL.md", Place: place}},
		{Skill: skills.Skill{Name: "off", Off: true, File: place.Folder + "/off/SKILL.md", Place: place}},
		{Skill: skills.Skill{Name: "mine", OnlyUser: true, File: own.Folder + "/mine/SKILL.md", Place: own}},
		{Skill: skills.Skill{Name: "bare", File: own.Folder + "/bare/SKILL.md", Place: own}},
		{Skill: skills.Skill{Name: "page-title", Description: "Writes the title.", OnlyModel: true, File: own.Folder + "/Page Title/SKILL.md", Place: own}},
	}
	list := FitSkills(found, MaxSkillList)
	const want = `"/ida/bakery/.agents/skills"/NAME/SKILL.md:
- proof: Checks a page.
"/ida/\"own\"/skills"/NAME/SKILL.md:
- bare
- page-title (in "Page Title"): Writes the title.`
	if got := list.whole(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for _, line := range list.Lines {
		if line.Told != toldWhole {
			t.Errorf("%s is told as %q", line.Name, line.Told)
		}
	}
	if got := FitSkills(nil, MaxSkillList).whole(); got != "" {
		t.Errorf("no skills give %q", got)
	}
}

// The model puts a path from a note in a command as it stands there.
func TestBashFindsAQuotedPath(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"rye\u3000bread", "rye\u00a0bread", "👩\u200d🍳", "a $HOME `echo b` \"c\" \\d 'e'",
		"a\n$(echo b) `echo b` \"c\" \\d 'e'\t\u0085"} {
		file := filepath.Join(folder, name)
		if err := os.WriteFile(file, []byte("Checks."), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.CommandContext(t.Context(), "bash", "-c", "cat "+ForBash(file)).CombinedOutput()
		if string(out) != "Checks." || err != nil {
			t.Errorf("%s gives %s, %v", ForBash(file), out, err)
		}
	}
	if got := skillHeading("/ida/a\nb"); strings.Contains(got, "\n") {
		t.Errorf("a path has a line of its own in %s", got)
	}
}

// The model puts a skill's name in the place of NAME, in double quotes.
func TestAFolderThatBashWouldRunIsQuoted(t *testing.T) {
	const name = "$(id)"
	f := skills.Found{Skill: skills.Skill{Name: name, File: "/ida/skills/" + name + "/SKILL.md", Place: skills.Place{Folder: "/ida/skills"}}}
	if got := FitSkills([]skills.Found{f}, MaxSkillList).Lines[0].Label; got != `- $(id) (in "\$(id)")` {
		t.Errorf("its line is %s", got)
	}
}

// Each step takes from the last place first, and only as much as it has to.
func TestTheListOfSkillsIsMadeToFit(t *testing.T) {
	const near, far = "/bakery/.agents/skills", "/ida/.agents/skills"
	for _, c := range []struct {
		near, far int // skills with 80 characters each
		told      [2]string
		more      string
		least     int // bytes of the list: no room is wasted
	}{
		{10, 40, [2]string{"whole 10", "whole 40"}, "", 0},
		{10, 200, [2]string{"whole 10", "short 200"}, "", MaxSkillList - 201},
		{100, 200, [2]string{"short 100", "short 200"}, "", MaxSkillList - 101},
		{30, 500, [2]string{"whole 30", "name 500"}, "", 0}, // the first are whole again when the others are names
		{140, 500, [2]string{"short 140", "name 500"}, "", MaxSkillList - 141},
		{400, 500, [2]string{"name 400", "name 500"}, "", 0},
		{500, 999, [2]string{"name 500", "name 976, none 23"}, `23 more skills have no room here. Look in: "/ida/.agents/skills"`, MaxSkillList - 11},
		{1600, 9, [2]string{"name 1437, none 163", "none 9"}, `172 more skills have no room here. Look in: "/bakery/.agents/skills", "/ida/.agents/skills"`, MaxSkillList - 11},
	} {
		list := FitSkills(slices.Concat(someSkills(near, c.near, 80), someSkills(far, c.far, 80)), MaxSkillList)
		if got := [2]string{list.counted(near), list.counted(far)}; got != c.told {
			t.Errorf("%d and %d are told as %q, want %q", c.near, c.far, got, c.told)
		}
		if n := len(list.whole()); n > MaxSkillList || n < c.least {
			t.Errorf("%d and %d have %d bytes, want %d to %d", c.near, c.far, n, c.least, MaxSkillList)
		}
		if list.more != c.more {
			t.Errorf("%d and %d end with %q", c.near, c.far, list.more)
		}
		for i, line := range list.Lines[1:] {
			if before := list.Lines[i]; before.Label == "" && line.Label != "" && line.Place == before.Place {
				t.Errorf("%d and %d: %s is left out before %s", c.near, c.far, before.Name, line.Name)
			}
		}
	}
}

// Whatever there is, the list is within its limit, and every skill is in it or
// counted.
func TestAnyListOfSkills(t *testing.T) {
	seed := rand.Uint64() //nolint:gosec // sample data
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // sample data
	for range 40 {
		var found []skills.Found
		for i := range 1 + random.IntN(6) {
			folder := fmt.Sprintf("/bakery/%d/%s", i, strings.Repeat("é", random.IntN(200)))
			found = append(found, someSkills(folder, random.IntN(100), random.IntN(300))...)
		}
		limit := random.IntN(MaxSkillList)
		list := FitSkills(found, limit)
		if n := len(list.whole()); n > limit {
			t.Fatalf("%d bytes with a limit of %d", n, limit)
		}
		left := 0
		for _, line := range list.Lines {
			if (line.Label == "") != (line.Told == "") {
				t.Fatalf("%q is told as %q", line.Label, line.Told)
			}
			if line.Label == "" {
				left++
			}
		}
		if len(list.Lines) != len(found) || list.more != "" && !strings.HasPrefix(list.more, fmt.Sprint(left, " more skill")) || (left == 0) != (list.more == "") && limit > 100 {
			t.Fatalf("%d of %d are left out, and it says %q", left, len(found), list.more)
		}
	}
}

func TestSkillListKeepsDescriptionsShort(t *testing.T) {
	found := someSkills("/src", 2, 160)
	found[1].Description = strings.Repeat("🍞", 161)
	lines := FitSkills(found, MaxSkillList).Lines
	if line := lines[0]; line.Told != toldWhole || line.Label != "- loaf-000: "+strings.Repeat("r", 160) {
		t.Fatalf("%s: %q", line.Told, line.Label)
	}
	if line := lines[1]; line.Told != toldShort || line.Label != "- loaf-001: "+strings.Repeat("🍞", 157)+"..." {
		t.Fatalf("%s: %q", line.Told, line.Label)
	}
}
