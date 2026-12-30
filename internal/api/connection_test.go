package api

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHeaders(t *testing.T) {
	var got http.Header
	c := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		_, _ = w.Write([]byte(`{"loaves":2}`))
	}))
	c.Env = []string{"OVEN_KEY=old", "OVEN_KEY=warm1", "TEAM=rye", "OVEN_KEY_2=x"}
	c.Headers = map[string]string{"Authorization": "Bearer ${OVEN_KEY}", "x-api-key": "", "X-Team": "${TEAM}-$TEAM"}
	base := http.Header{"X-Api-Key": {"k"}, "X-Version": {"2"}}
	if err := c.Get(t.Context(), "/bake", nil, base, "loaves", &struct{}{}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Authorization": "Bearer warm1", "X-Team": "rye-$TEAM", "X-Version": "2", "User-Agent": "deshi", "X-Title": "Deshi",
	} {
		if got.Get(name) != want {
			t.Errorf("%s: got %q", name, got.Get(name))
		}
	}
	if _, ok := got["X-Api-Key"]; ok {
		t.Error("an empty value has to remove a header")
	}
	if len(base) != 2 {
		t.Errorf("the caller's headers were changed: %v", base)
	}
}

// The chat's id is not taken from the environment. Without a chat a header that
// needs one is left out, whatever else is in it.
func TestTheSessionInAHeader(t *testing.T) {
	c := offline(nil)
	c.Env = []string{"DESHI_SESSION=stale", "TEAM=rye"}
	c.Headers = map[string]string{
		"X-Loaf": "${DESHI_SESSION}", "x-tray": "${TEAM}/${DESHI_SESSION}", "X-Team": "${TEAM}", "X-Plain": "$DESHI_SESSION",
	}
	base := http.Header{"X-Tray": {"base"}}
	for session, want := range map[string][4]string{
		"chat-1": {"chat-1", "rye/chat-1", "rye", "$DESHI_SESSION"},
		"":       {"", "base", "rye", "$DESHI_SESSION"},
	} {
		c.Session = session
		h, err := c.header(base)
		if err != nil {
			t.Fatal(err)
		}
		if got := [4]string{h.Get("X-Loaf"), h.Get("X-Tray"), h.Get("X-Team"), h.Get("X-Plain")}; got != want {
			t.Errorf("for %q got %q", session, got)
		}
	}
	c.Session, c.Headers = "", map[string]string{"X-Tray": "${GATE}/${DESHI_SESSION}"}
	if _, err := c.header(base); err != nil {
		t.Errorf("a header that is left out needs no variable: %v", err)
	}
}

// Whoever reads the error looks for the chat by its id.
func TestTheSessionIsNoSecret(t *testing.T) {
	c := offline(nil)
	c.Session, c.Key, c.Env = "20261225-101500-abcd", "warm-key", []string{"GATE=gate-key-34"}
	c.Headers = map[string]string{"X-Loaf": "${DESHI_SESSION}", "X-Session-Token": "${DESHI_SESSION}", "X-Gate": "${GATE}"}
	if got := c.clean("no " + c.Session + " for warm-key and gate-key-34"); got != "no "+c.Session+" for [key] and [key]" {
		t.Errorf("got %q", got)
	}
	// Nor is it one beside other text, which may be a key.
	c.Headers = map[string]string{"X-Cache-Key": "chat-${DESHI_SESSION}", "Authorization": "Bearer oven-56:${DESHI_SESSION}:${GATE}"}
	for said, want := range map[string]string{
		"no budget left for chat-" + c.Session:               "no budget left for [key]" + c.Session,
		"not oven-56:" + c.Session + ":gate-key-34":          "not [key]" + c.Session + "[key]",
		"not Bearer oven-56:" + c.Session + ", nor " + c.Key: "not [key]" + c.Session + ", nor [key]",
		"no " + c.Session + " with oven-56: in front":        "no " + c.Session + " with [key] in front",
	} {
		if got := c.clean(said); got != want {
			t.Errorf("%q became %q", said, got)
		}
	}
}

func TestNothingIsSentWithoutWhatItNeeds(t *testing.T) {
	var requests atomic.Int32
	c := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	c.Env = []string{"EMPTY=", "LINES=warm\n"}
	for value, want := range map[string]string{
		"Bearer ${OVEN_KEY}": "the variable OVEN_KEY is not set",
		"${EMPTY}":           "the variable EMPTY is not set",
		"${LINES}":           "the header X-Oven has a line break or another control character in it",
	} {
		c.Headers = map[string]string{"X-Oven": value}
		if e := failed(t, c); e.Kind != NoKey || e.Message != want {
			t.Errorf("%s: %+v", value, e)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
	for _, url := range []string{"", "oven", "ftp://oven.example", "http://", "http://oven.example:x"} {
		if e := failed(t, reach(t, url)); e.Kind != NotFound || !strings.Contains(e.Message, "is not the address of a server") {
			t.Errorf("%q: %+v", url, e)
		}
	}
}

// The key goes along with a redirect, so none is followed to another host.
func TestRedirects(t *testing.T) {
	var strayed atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { strayed.Add(1) }))
	defer other.Close()
	mux := http.NewServeMux()
	mux.Handle("/bake", http.RedirectHandler("/kitchen/bake", http.StatusTemporaryRedirect))
	mux.HandleFunc("/kitchen/bake", func(w http.ResponseWriter, r *http.Request) {
		answer{status: 400, body: r.Method + " with key " + r.Header.Get("X-Oven")}.ServeHTTP(w, r)
	})
	mux.Handle("/away/bake", http.RedirectHandler(other.URL+"/bake?with=query", http.StatusTemporaryRedirect))
	mux.Handle("/moved/bake", http.RedirectHandler("/kitchen/bake", http.StatusMovedPermanently)) // makes it a GET
	mux.Handle("/round/bake", http.RedirectHandler("/round/bake", http.StatusPermanentRedirect))
	c := serve(t, mux)
	c.Headers = map[string]string{"X-Oven": "warm"}
	base := c.URL

	if e := failed(t, c); e.Message != "POST with key warm" {
		t.Errorf("on the same host: %+v", e)
	}
	for path, target := range map[string]string{
		"/away": other.URL + "/bake", "/moved": base + "/kitchen/bake", "/round": base + "/round/bake",
	} {
		c.URL = base + path
		want := base + path + "/bake sends the request on to " + target + ", which is not this connection's address"
		if e := failed(t, c); e.Kind != NotFound || e.Status < 300 || e.Message != want {
			t.Errorf("%s: %+v", path, e)
		}
	}
	if n := strayed.Load(); n != 0 {
		t.Errorf("%d requests went to another host", n)
	}
}

func TestNoConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if e := failed(t, reach(t, "http://"+l.Addr().String())); e.Kind != Unreachable || !strings.Contains(e.Message, "refused") {
		t.Errorf("a closed port: %+v", e)
	}
	secure := httptest.NewUnstartedServer(answer{status: 200})
	secure.Config.ErrorLog = quiet()
	secure.StartTLS()
	defer secure.Close()
	if e := failed(t, reach(t, secure.URL)); e.Kind != Certificate {
		t.Errorf("a certificate nobody knows: %+v", e)
	}
	dropped := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	if e := failed(t, dropped); e.Kind != Broken {
		t.Errorf("a server that hangs up: %+v", e)
	}
}

// Whatever a server or a proxy repeats, no key gets into an error.
func TestKeysAreRemoved(t *testing.T) {
	const key, gateway, written = "rye-key/1+2", "gate-key-34", "written-out-56"
	echo := func(w http.ResponseWriter, r *http.Request) {
		all := strings.Join([]string{key, gateway, written, "sour"}, " ")
		w.Header().Set("Request-Id", "id "+all)
		body := map[string]string{
			"/words": `{"error":{"code":"code ` + all + `","message":"words ` + all + `"}}`,
			"/other": `{"detail":"` + strings.ReplaceAll(all, "/", `\/`) + `"}`,
			"/plain": strings.Repeat("-", maxMessage-20) + all,
		}[strings.TrimSuffix(r.URL.Path, "/bake")]
		answer{status: 404, body: body}.ServeHTTP(w, r)
	}
	c := serve(t, http.HandlerFunc(echo))
	c.Key = key
	c.Env = []string{"GATE=" + gateway}
	c.Headers = map[string]string{"X-Gate": "${GATE}", "Authorization": "Bearer " + written, "X-Bread": "sour"}
	base := strings.Replace(c.URL, "http://", "http://baker:door-pass-78@", 1)
	for _, path := range []string{"/words", "/other", "/plain", "/" + key} {
		c.URL = base + path
		e := failed(t, c)
		all := strings.Join([]string{e.Error(), e.Code, e.RequestID}, " ")
		for _, secret := range []string{"rye-key", "gate-key", "written-out", "door-pass"} {
			if strings.Contains(all, secret) {
				t.Errorf("%s: %s in %q", path, secret, all)
			}
		}
		if !strings.Contains(all, "[key]") || !strings.Contains(e.RequestID, "sour") {
			t.Errorf("%s: got %q", path, all)
		}
	}
	c.URL = "ftp://baker:door-pass-78@oven.example"
	if e := failed(t, c); strings.Contains(e.Message, "door-pass") {
		t.Errorf("got %q", e.Message)
	}
}
