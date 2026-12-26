package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/afrase/deshi"
)

// skills lists the skills for a chat in the current folder, or turns those of a name
// on or off.
func skills(args []string, std streams) error {
	what := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		what, args = args[0], args[1:]
	}
	name := ""
	switch what {
	case "":
	case "on", "off":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return wrong("after skills " + what + " comes the name of a skill")
		}
		name, args = strings.TrimPrefix(args[0], "/"), args[1:] // the list has them with a slash
	default:
		return wrong("after skills comes nothing, or on or off and the name of a skill")
	}
	if err := parse(flag.NewFlagSet("deshi skills "+what, flag.ContinueOnError), args); err != nil {
		return err
	}
	folder, err := os.Getwd()
	if err != nil {
		return err
	}
	harness, err := newHarness("")
	if err != nil {
		return err
	}
	if what == "" {
		return listSkills(harness, folder, std)
	}
	return turnSkill(harness, folder, name, what == "on", std)
}

func turnSkill(harness *deshi.Harness, folder, name string, on bool, std streams) error {
	all, err := harness.Skills(folder)
	if err != nil {
		return err
	}
	// Else a slip would be kept for ever. One that is off somewhere else can be turned
	// on from here.
	if !on && !slices.ContainsFunc(all, func(s deshi.Skill) bool { return s.Name == name }) {
		return fmt.Errorf("there is no skill %q for this folder: deshi skills lists them", name)
	}
	if err := harness.TurnSkill(name, on); err != nil {
		return err
	}
	if on {
		say(std.err, "Skills with the name "+name+" are on, in every folder.")
	} else {
		say(std.err, "Skills with the name "+name+" are off, in every folder.")
	}
	return nil
}

func listSkills(harness *deshi.Harness, folder string, std streams) error {
	places, placesErr := harness.SkillPlaces(folder)
	all, err := harness.Skills(folder)
	if len(all) == 0 && placesErr == nil {
		say(std.err, "There is no skill yet: each is a folder with a SKILL.md, in .agents/skills of the project or of your home folder.")
	}
	home, _ := os.UserHomeDir() // without one the paths are whole
	if failed := printSkills(std.out, all, home); failed != nil {
		return failed
	}
	var last []string
	if line := overLimit(all); line != "" {
		last = append(last, line)
	}
	for _, p := range places {
		if p.Err != nil {
			last = append(last, short(p.Folder, home)+" can't be read: "+p.Err.Error())
		}
	}
	if len(all) > 0 && len(last) > 0 {
		last = append([]string{""}, last...)
	}
	for _, line := range last {
		if _, failed := fmt.Fprintln(std.out, plain(line)); failed != nil {
			return failed
		}
	}
	return err
}

// printSkills prints two lines for each skill: what it is for or why chats don't
// have it, and its folder.
func printSkills(out io.Writer, all []deshi.Skill, home string) error {
	const (
		width  = 78
		widest = 20 // of the names; a longer one pushes its text to the right
	)
	column := 0
	for _, s := range all {
		column = max(column, min(utf8.RuneCountInString(s.Name), widest))
	}
	column += len("/") + 3
	for _, s := range all {
		text := s.Description
		if state := stateOfSkill(s, home); state != "" {
			text = state
		} else {
			text = byWords(text, width-column)
		}
		if _, err := fmt.Fprintf(out, "%-*s %s\n%*s%s\n", column-1, "/"+plain(s.Name), plain(text), column, "", plain(short(filepath.Dir(s.File), home))); err != nil {
			return err
		}
	}
	return nil
}

// stateOfSkill says what else there is to know than what a skill is for, "" for
// nothing.
func stateOfSkill(s deshi.Skill, home string) string {
	switch {
	case s.Off:
		return "(off)"
	case s.Err != nil:
		return "(can't be used: " + s.Err.Error() + ")"
	case s.HiddenBy != "":
		return "(not used here: " + short(filepath.Dir(s.HiddenBy), home) + " comes first)"
	case s.OnlyUser && s.OnlyModel:
		return "(not used: its front matter keeps it from you and from the model)"
	case s.OnlyUser:
		return "(only by its name, the model isn't told of it)"
	case s.OnlyModel:
		return "(only for the model, not by its name)"
	default:
		return ""
	}
}

// overLimit says what the model doesn't hear of the skills since there are too many.
func overLimit(all []deshi.Skill) string {
	const most = 10
	named := 0
	var untold []string
	for _, s := range all {
		switch {
		case !s.ForModel():
		case s.Told == "":
			untold = append(untold, s.Name)
		case s.Told == "name":
			named++
		}
	}
	var what []string
	if named > 0 {
		what = append(what, fmt.Sprintf("get %s by name only", counted(named)))
	}
	if n := len(untold); n > 0 {
		names := strings.Join(untold[:min(n, most)], ", ")
		if n > most {
			names += fmt.Sprintf(" and %d more", n-most)
		}
		what = append(what, fmt.Sprintf("aren't told of %d: %s", n, names))
	}
	if what == nil {
		return ""
	}
	return "The list is over its limit: chats " + strings.Join(what, " and ")
}

func counted(skills int) string {
	if skills == 1 {
		return "1 skill"
	}
	return fmt.Sprintf("%d skills", skills)
}

// short writes a path in the home folder with a ~.
func short(path, home string) string {
	if below, ok := strings.CutPrefix(path, home+"/"); ok && home != "" {
		return "~/" + below
	}
	return path
}

// byWords gives as many words of a text as have room, and says if some are missing.
func byWords(text string, most int) string {
	const more = " ..."
	runes := []rune(text)
	if len(runes) <= most {
		return text
	}
	part := string(runes[:most-len(more)+1]) // a space there ends a word that fits
	if i := strings.LastIndexByte(part, ' '); i > 0 {
		return part[:i] + more
	}
	return string(runes[:most-len(more)]) + more
}
