package skills

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The lines between the fences, and what comes of them as
// "name|description|hint|who may use it".
func TestFrontMatter(t *testing.T) {
	for front, want := range map[string]string{
		"name: proof\ndescription: Checks a page.":                                     "proof|Checks a page.||",
		"description: Checks a page.  # a comment\nname:\tproof # b":                   "proof|Checks a page.||",
		"description: Use when: a page is new, or #1 of a shelf#2":                     "|Use when: a page is new, or||",
		"description: Checks a page\n  and its shelf # not the last\n\n  too\nname: a": "a|Checks a page and its shelf too||",
		"description:\n  Checks a page.":                                               "|Checks a page.||",
		"description:   # below\n  # and here\n  Checks a page.":                       "|Checks a page.||",
		`description: "Checks \"a\" page: \u00e9 \x41 # no comment" # one`:             `|Checks "a" page: é A # no comment||`,
		"description: \"Checks \\\n   a page\n\n  too\"  # one\n\n":                    "|Checks a page too||",
		`description: 'It''s a \n page' `:                                              `|It's a \n page||`,
		`description: "Rye" and "oat" pages.`:                                          `|"Rye" and "oat" pages.||`,
		`description: "Checks a page`:                                                  `|"Checks a page||`,
		`description: "Looks in C:\pages"`:                                             `|"Looks in C:\pages"||`,
		"description: |\n  Checks\n    a page.  # kept\n\n  Too.\nname: a":             "a|Checks a page. # kept Too.||",
		"description: >-\n  Checks\n  a page.":                                         "|Checks a page.||",
		"description: |2 # indent\n    Checks\n  a page.":                              "|Checks a page.||",
		"description: >+1\n Checks.\ndescription: |-\n Bakes.":                         "|Bakes.||",
		"description:\n  >-\n  Checks.":                                                "|Checks.||",
		"description: Checks.\nwhen_to_use: Use before\n  it is out.":                  "|Checks. Use before it is out.||",
		"when_to_use: Use it.":                                                         "|First line. Use it.||",
		"description: [a, b]\nname: [c]\nargument-hint: [page] [shelf] # d":            "|First line.|[page] [shelf]|",
		"description: [Beta] Checks a page. # c\nwhen_to_use: [a,\n  b]":               "|[Beta] Checks a page.||",
		"description: **Rye** only\n  [or oat]":                                        "|**Rye** only [or oat]||",
		"description: {a: b}\n\nwhen_to_use: {new} pages":                              "|First line. {new} pages||",
		"description: !Checks a page.\nwhen_to_use: *b # c":                            "|First line.||",
		"description:\n  - a\n  - b\nname:\n- c":                                       "|First line.||",
		"description: &a Checks.\nname: *a":                                            "|First line.||",
		"argument-hint: \"[page]\"\ndescription: -":                                    "|First line.|[page]|",
		"argument-hint: <page>":                                                        "|First line.|<page>|",
		"disable-model-invocation: True\nuser-invocable: 'false'":                      "|First line.||user model",
		"disable-model-invocation: \"FALSE\" # a\nuser-invocable:\n  true":             "|First line.||",
		"\"disable-model-invocation\": true":                                           "|First line.||user",
		"name: a b":                                                                    "|First line.||",
		"name: a/b":                                                                    "|First line.||",
		"name: \"a\\eb\"\ndescription: \"a\\eb\"":                                      "ab|ab||",
		"metadata:\n  name: inner\n  description: inner\nallowed-tools: Read":          "|First line.||",
		"  name: indented":                                                             "|First line.||",
		"name: a\nx.y: z\n  goes on\nname:b":                                           "a|First line.||",
		"":                                                                             "|First line.||",
	} {
		for _, end := range []string{"\n", "\r\n"} {
			file := strings.ReplaceAll("---\n"+front+"\n---\n\n## - First line.\nSecond.\n", "\n", end)
			got, err := parse(file)
			may := ""
			if got.onlyUser {
				may = "user"
			}
			if got.onlyModel {
				may = strings.TrimSpace(may + " model")
			}
			if s := strings.Join([]string{got.name, got.description, got.hint, may}, "|"); s != want || err != nil {
				t.Errorf("%q: got %q, %v, want %q", front, s, err, want)
			}
			before, _, _ := strings.Cut(file, "## - First")
			if got.line != strings.Count(before, "\n") || !strings.HasPrefix(got.text, end+"## - First line.") {
				t.Errorf("%q: line %d is %q", front, got.line, got.text)
			}
		}
	}
}

func TestNoFrontMatter(t *testing.T) {
	for file, want := range map[string]string{
		"": "", "\n\n---\n# Rolls\n\nMore": "Rolls", "----\nname: a\n---": "name: a", "--- a\nb": "a",
	} {
		if got, err := parse(file); got.description != want || got.name != "" || got.text != file || got.line != 1 || err != nil {
			t.Errorf("%q: got %+v, %v", file, got, err)
		}
	}
	if got, err := parse("--- \t\nname: a\n--- \nText"); got.name != "a" || got.text != "Text" || err != nil {
		t.Errorf("with spaces after the lines: got %+v, %v", got, err)
	}
	for _, file := range []string{"---", "---\n", "---\nname: a\n ---\n"} {
		got, err := parse(file)
		wantError(t, err, "its front matter has no closing ---")
		if got.text != file {
			t.Errorf("%q: the text is %q", file, got.text)
		}
	}
}

// A guess could show the model what the author has hidden.
func TestSwitchesThatNobodyCanRead(t *testing.T) {
	for _, value := range []string{"", " yes", " [true]", " &a true", " true false", " \"true", " null", "\n  - true"} {
		for _, name := range []string{fieldOnlyUser, fieldUserMayDo} {
			got, err := parse("---\nname: a\n" + name + ":" + value + "\n---\n")
			wantError(t, err, name+" in its front matter has to be true or false")
			if got.name != "a" {
				t.Errorf("%q: the name is %q", value, got.name)
			}
		}
	}
}

// Nor may a switch go unseen that stands in another form of YAML, or in none.
func TestSwitchesThatNobodySees(t *testing.T) {
	for _, front := range []string{
		"  name: a\n  NAME: true", "{description: Bakes., NAME: true}", "{\n  NAME: true\n}", "{\"NAME\" : true}",
		"NAME:true", "NAME: false\n- NAME: true",
	} {
		for _, name := range []string{fieldOnlyUser, fieldUserMayDo} {
			_, err := parse("---\n" + strings.ReplaceAll(front, "NAME", name) + "\n---\n")
			wantError(t, err, name+" in its front matter has to be true or false")
		}
	}
	for _, front := range []string{
		"# disable-model-invocation: true", "metadata:\n  user-invocable: false", "tags:\n- user-invocable", "description: >\n  Sets user-invocable: false.",
	} {
		if a, err := parse("---\n" + front + "\n---\n"); err != nil || a.onlyUser || a.onlyModel {
			t.Errorf("%q: got %+v, %v", front, a, err)
		}
	}
}

func TestShorten(t *testing.T) {
	for _, c := range []struct {
		text string
		most int
		want string
	}{{"rye bread", 9, "rye bread"}, {"rye bread", 8, "rye b..."}, {"éééé", 4, "éééé"}, {"ééééé", 4, "é..."}, {"rye bread", 3, "..."}} {
		if got := Shorten(c.text, c.most); got != c.want {
			t.Errorf("%q in %d: %q", c.text, c.most, got)
		}
	}
	got, err := parse("---\ndescription: " + strings.Repeat("é ", 600) + "\nwhen_to_use: late\n---\n")
	if n := utf8.RuneCountInString(got.description); n != MaxDescription || !strings.HasSuffix(got.description, "...") || err != nil {
		t.Errorf("a long description has %d characters, %v", n, err)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"---\nname: a\ndescription: \"x\\u00e9\\\n y\" # c\nwhen_to_use: >-2\n  b\n---\ntext",
		"---\nuser-invocable: 'fa''lse'\nargument-hint: [a] [b]\n---", "---\r\nname:\r\n  b\r\n---\r\n", "\"", "---\nname: \"\\",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, file string) {
		a, _ := parse(file)
		if a.name != "" && !usable(a.name) || strings.ContainsAny(a.description+a.hint, "\n\r\x00\x1b") {
			t.Errorf("got %+v", a)
		}
		if utf8.ValidString(file) && utf8.RuneCountInString(a.description) > MaxDescription || !strings.HasSuffix(file, a.text) {
			t.Errorf("got %+v", a)
		}
	})
}
