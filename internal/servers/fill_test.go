package servers

import (
	"slices"
	"strings"
	"testing"
)

func TestFill(t *testing.T) {
	t.Setenv("GARDEN", "of the program itself")
	env := []string{"KEY=old", "KEY=" + madeUp, "EMPTY=", "LOOP=${KEY}", "KEYS=no", "odd"}
	before := Server{
		Kind: Local, Command: "${NONE:-oven}", Args: []string{"--key=${KEY}", "${LOOP}", "$KEY ${} ${1} ${a b} ${KEY", "${EMPTY:-x}|${NONE:-}|${NONE:-a:-b $c}"},
		Env: map[string]string{"A": "${KEY}${KEY}", "${KEY}": "name"},
	}
	got, err := before.Fill(env)
	must(t, err)
	want := Server{
		Kind: Local, Command: "oven", Args: []string{"--key=" + madeUp, "${KEY}", "$KEY ${} ${1} ${a b} ${KEY", "||a:-b $c"},
		Env: map[string]string{"A": madeUp + madeUp, "${KEY}": "name"}, filled: got.filled,
	}
	wantServers(t, []Server{got}, []Server{want})
	if before.Args[0] != "--key=${KEY}" || before.Env["A"] != "${KEY}${KEY}" {
		t.Errorf("the one before is now %+v", before)
	}

	remote := Server{Kind: Remote, URL: "${HOST}/mcp", Headers: map[string]string{"Authorization": "Bearer ${KEY}", "X": "${GARDEN}"}}
	_, err = remote.Fill(env)
	if err == nil || err.Error() != "the variables GARDEN, HOST are not set" {
		t.Errorf("got %v", err)
	}
	_, err = Server{Kind: Remote, URL: "${HOST}"}.Fill(nil)
	if err == nil || err.Error() != "the variable HOST is not set" {
		t.Errorf("got %v", err)
	}

	// What a variable brings in is checked too, and never told.
	for words, env := range map[string][]string{
		"has to begin with https://": {"HOST=" + madeUp, "GARDEN=a"},
		"the url":                    {"HOST=${" + "KEY}", "GARDEN=a", "KEY=a"},
		"the value of the header X":  {"HOST=https://a.example", "GARDEN=" + madeUp + "\n"},
	} {
		_, err := remote.Fill(append(env, "KEY=a"))
		wantError(t, err, words)
		if err != nil && strings.Contains(err.Error(), madeUp) {
			t.Errorf("the key is in the error: %v", err)
		}
	}
	_, err = Server{Kind: Local, Command: "${EMPTY}"}.Fill(env)
	wantError(t, err, "no command")
	broken := one(t, ownFormat, `{"type": "sse"}`)
	_, err = broken.Fill(env)
	wantError(t, err, "sse")
}

// Whatever Fill takes from the environment is named, however the file writes it.
func TestVariables(t *testing.T) {
	for raw, want := range map[string]string{
		`{"command": "${OVEN:-oven}", "args": ["\u0024{RYE}", "$RYE ${} ${1}"], "env": {"A": "$\u007bKEY}${KEY}", "${NAME}": ""}}`:      "KEY OVEN RYE",
		`{"url": "https://${HOST}/mcp", "headers": {"X": "$\u007BKEY\u007D"}, "oauth": {"clientId": "a", "clientSecret": "${SECRET}"}}`: "HOST KEY SECRET",
		`{"type": "http", "url": "https://a.example/mcp", "command": "${OVEN}", "note": "${NOTE}"}`:                                     "",
	} {
		s := one(t, projectFormat, raw)
		if got := strings.Join(s.Variables(), " "); got != want {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
		_, err := s.Fill(nil)
		for name := range strings.FieldsSeq(want) {
			if name != "OVEN" && (err == nil || !strings.Contains(err.Error(), name)) {
				t.Errorf("%s: %s isn't filled: %v", raw, name, err)
			}
		}
	}
}

func TestSecrets(t *testing.T) {
	folder := t.TempDir()
	s, err := Server{
		Kind: Local, Command: "${WHERE}/oven", Args: []string{"${KEY}", "typed", "${NONE:-default}"},
		Env: map[string]string{"A": "plain", "B": "pre-${KEY}", "C": folder, "D": "/not/there", "E": ""},
	}.Fill([]string{"KEY=" + madeUp, "WHERE=" + folder})
	must(t, err)
	if got, want := s.Secrets(), []string{"/not/there", "plain", "pre-" + madeUp, madeUp}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTogether(t *testing.T) {
	bad := one(t, projectFormat, `{"type": "sse"}`).Err
	own := []Server{{Name: "oven", Command: "own"}, {Name: "garden", Command: "own"}, {Name: "pond", Command: "own"}, {Name: "Oven", Command: "own"}}
	project := []Server{{Name: "shed", Err: bad}, {Name: "pond", Err: bad}, {Name: "garden", Command: "project", Off: true}, {Name: "bed", Command: "project"}}
	var got []string
	for _, s := range Together(own, project) {
		got = append(got, s.Name+" "+s.Command)
	}
	if want := []string{"Oven own", "bed project", "garden project", "oven own", "pond own", "shed "}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
