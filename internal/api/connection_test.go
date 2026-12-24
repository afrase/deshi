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
		"Authorization": "Bearer warm1", "X-Team": "rye-$TEAM", "X-Version": "2", "User-Agent": "deshi",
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
		if e := failed(t, connect(t, url)); e.Kind != NotFound || !strings.Contains(e.Message, "is not the address of a server") {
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
	if e := failed(t, connect(t, "http://"+l.Addr().String())); e.Kind != Unreachable || !strings.Contains(e.Message, "refused") {
		t.Errorf("a closed port: %+v", e)
	}
	secure := httptest.NewUnstartedServer(answer{status: 200})
	secure.Config.ErrorLog = quiet()
	secure.StartTLS()
	defer secure.Close()
	if e := failed(t, connect(t, secure.URL)); e.Kind != Certificate {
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
