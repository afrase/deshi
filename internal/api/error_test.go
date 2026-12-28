package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// answer is what a server says to every request.
type answer struct {
	status int
	header map[string]string
	body   string
}

func (a answer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	for name, value := range a.header {
		w.Header().Set(name, value)
	}
	w.WriteHeader(a.status)
	_, _ = w.Write([]byte(a.body))
}

func serve(t *testing.T, h http.Handler) *Connection {
	t.Helper()
	web := httptest.NewServer(h)
	t.Cleanup(web.Close)
	return reach(t, web.URL)
}

func reach(t *testing.T, url string) *Connection {
	t.Helper()
	client := NewClient()
	t.Cleanup(client.CloseIdleConnections)
	return &Connection{URL: url, HTTP: client}
}

// failed posts to the connection and gives the Error it must end in.
func failed(t *testing.T, c *Connection) *Error {
	t.Helper()
	events, err := c.Post(t.Context(), "/bake", http.Header{}, []byte(`{}`))
	if err == nil {
		defer events.Close()
		for err == nil {
			_, err = events.Next()
		}
	}
	e, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("got %v, which is no Error", err)
	}
	return e
}

func TestKinds(t *testing.T) {
	typed := func(typ string) string { return `{"type":"error","error":{"type":"` + typ + `","message":"No bread"}}` }
	coded := func(code string) string { return `{"error":{"type":"x","code":"` + code + `","message":"No bread"}}` }
	for _, c := range []struct {
		status int
		body   string
		kind   Kind
		code   string
	}{
		{400, typed("invalid_request_error"), Refused, "invalid_request_error"},
		{400, coded("context_length_exceeded"), TooBig, "context_length_exceeded"},
		{401, typed("authentication_error"), KeyRefused, "authentication_error"},
		{402, typed("billing_error"), NoMoney, "billing_error"},
		{403, typed("permission_error"), NotAllowed, "permission_error"},
		{404, typed("not_found_error"), NotFound, "not_found_error"},
		{405, typed("invalid_request_error"), Refused, "invalid_request_error"},
		{408, "", ServerError, ""},
		{409, typed("conflict_error"), ServerError, "conflict_error"},
		{413, typed("invalid_request_error"), TooBig, "invalid_request_error"},
		{413, "<html>", TooBig, ""},
		{422, `{"detail":"No bread"}`, Refused, ""},
		{429, typed("rate_limit_error"), RateLimit, "rate_limit_error"},
		{429, `{"error":{"type":"rate_limit_error","message":"m","details":{"error_code":"enforced_spend_limit_reached"}}}`, NoMoney, "enforced_spend_limit_reached"},
		{429, coded("credit_balance_exhausted"), NoMoney, "credit_balance_exhausted"},
		{429, coded("project_spend_limit_exceeded"), NoMoney, "project_spend_limit_exceeded"},
		{429, coded("slow_down"), RateLimit, "slow_down"},
		{500, typed("api_error"), ServerError, "api_error"},
		{500, typed("authentication_error"), ServerError, "authentication_error"},
		{502, "<html><title>Bad gateway</title>", ServerError, ""},
		{503, coded("server_is_overloaded"), Overloaded, "server_is_overloaded"},
		{503, coded("capacity_exceeded"), Overloaded, "capacity_exceeded"},
		{504, typed("timeout_error"), ServerError, "timeout_error"},
		{529, typed("overloaded_error"), Overloaded, "overloaded_error"},
		{304, "", NotFound, ""},
	} {
		e := failed(t, serve(t, answer{status: c.status, body: c.body}))
		if e.Kind != c.kind || e.Status != c.status || e.Code != c.code || e.NoRetry || e.RetryAfter != 0 {
			t.Errorf("%d %s\ngot %+v, want %s", c.status, c.body, e, c.kind)
		}
	}
}

// A server or something before it may say in many ways what is wrong.
func TestWords(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":{"message":"No rye"}}`:            "No rye",
		`{"error":{"message":"No rye","code":422}}`: "No rye",
		`{"error":"No rye"}`:                        "No rye",
		`{"message":"No rye","error":null}`:         "No rye",
		`{"detail":"No\/rye"}`:                      `{"detail":"No/rye"}`,
		`[1]`:                                       `[1]`,
		"No rye\n":                                  "No rye",
		"No \xff rye":                               "No \uFFFD rye",
		"":                                          "Bad Request",
		"<html><TITLE>Too &amp; big</TITLE><p>Cloud</p>": "Too & big",
		strings.Repeat("é", 2000):                        strings.Repeat("é", 1022) + "...",
	} {
		if e := failed(t, serve(t, answer{status: 400, body: body})); e.Message != want {
			t.Errorf("%.80s\ngot %q", body, e.Message)
		}
	}
	e := failed(t, serve(t, answer{404, map[string]string{"Request-Id": "req_7"}, `{"error":"no model rye"}`}))
	if !strings.HasPrefix(e.Message, "http://127.0.0.1:") || !strings.HasSuffix(e.Message, "/bake: no model rye") || e.RequestID != "req_7" {
		t.Errorf("a 404 has to show the address: %+v", e)
	}
	e = failed(t, serve(t, answer{status: 400, body: `{"error":{"message":"m"},"request_id":"req_8"}`}))
	if e.RequestID != "req_8" || e.Error() != "refused (400): m" {
		t.Errorf("got %+v", e)
	}
}

// The APIs have other forms for an error inside a reply, and a gateway may give
// a status there as its code.
func TestAnErrorInsideAReply(t *testing.T) {
	const words = "No bread"
	for body, want := range map[string]Error{
		`{"type":"error","code":"rate_limit_exceeded","message":"No bread","param":null,"sequence_number":3}`:                   {Kind: RateLimit, Code: "rate_limit_exceeded"},
		`{"type":"error","code":"context_length_exceeded","message":"No bread","param":"input"}`:                                {Kind: TooBig, Code: "context_length_exceeded", Param: "input"},
		`{"type":"error","code":"overloaded_error","message":"No bread"}`:                                                       {Kind: Overloaded, Code: "overloaded_error"},
		`{"error":{"code":"capacity_exceeded","message":"No bread"}}`:                                                           {Kind: Overloaded, Code: "capacity_exceeded"},
		`{"type":"error","code":"ERR_OVEN","message":"No bread"}`:                                                               {Kind: Broken, Code: "ERR_OVEN"},
		`{"type":"response.failed","response":{"id":"r","output":[],"error":{"code":"server_error","message":"No bread"}}}`:     {Kind: ServerError, Code: "server_error"},
		`{"type":"response.failed","response":{"error":{"code":"invalid_image_format","message":"No bread"}}}`:                  {Kind: Refused, Code: "invalid_image_format"},
		`{"type":"response.failed","response":{"error":{"code":"misalignment_policy_violation","message":"No bread"}}}`:         {Kind: NotAllowed, Code: "misalignment_policy_violation"},
		`{"id":"x","choices":[],"error":{"code":429,"message":"No bread"}}`:                                                     {Kind: RateLimit},
		`{"error":{"code":"400","type":"None","param":"None","message":"No bread"}}`:                                            {Kind: Refused},
		`{"error":{"code":"unsupported_value","type":"invalid_request_error","param":"reasoning.effort","message":"No bread"}}`: {Kind: Refused, Code: "unsupported_value", Param: "reasoning.effort"},
		`{"error":{"code":7,"message":"No bread"}}`:                                                                             {Kind: Broken},
	} {
		want.Message = words
		c := serve(t, answer{200, map[string]string{"Content-Type": "text/event-stream"}, "data: " + body + "\n\n"})
		events, err := c.Post(t.Context(), "/bake", http.Header{}, []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		data, err := events.Next()
		if err != nil {
			t.Fatal(err)
		}
		if e, ok := errors.AsType[*Error](events.Failure(data)); !ok || *e != want {
			t.Errorf("%s\ngot  %+v\nwant %+v", body, e, want)
		}
		events.Close()
	}
	// Without a reason the whole reply is no message.
	if f := readFailure([]byte(`{"type":"response.failed","response":{"output":["long"],"error":null}}`)); strings.Contains(f.message, "long") {
		t.Errorf("got %+v", f)
	}
}

func TestRetryFacts(t *testing.T) {
	const date = "Thu, 24 Dec 2026 10:00:00 GMT"
	for _, c := range []struct {
		header  map[string]string
		after   time.Duration
		noRetry bool
	}{
		{map[string]string{"Retry-After": "3"}, 3 * time.Second, false},
		{map[string]string{"Retry-After": "0.5"}, time.Second / 2, false},
		{map[string]string{"Retry-After": "3", "Retry-After-Ms": "250"}, time.Second / 4, false},
		{map[string]string{"Retry-After": "3", "Retry-After-Ms": "soon"}, 3 * time.Second, false},
		{map[string]string{"Retry-After": "Thu, 24 Dec 2026 10:01:30 GMT", "Date": date}, 90 * time.Second, false},
		{map[string]string{"Retry-After": "Thu, 24 Dec 2026 09:00:00 GMT", "Date": date}, 0, false},
		{map[string]string{"Retry-After": "-3"}, 0, false},
		{map[string]string{"Retry-After": "NaN"}, 0, false},
		{map[string]string{"Retry-After": "1e300"}, 100 * 365 * 24 * time.Hour, false},
		{map[string]string{"X-Should-Retry": "false"}, 0, true},
		{map[string]string{"X-Should-Retry": "true"}, 0, false},
	} {
		e := failed(t, serve(t, answer{status: 529, header: c.header}))
		if e.RetryAfter != c.after || e.NoRetry != c.noRetry {
			t.Errorf("%v: %+v", c.header, e)
		}
	}
}

// A gateway may answer 200 with something else than a reply.
func TestGoodStatusWithoutAReply(t *testing.T) {
	for _, c := range []struct {
		kind, body string
		want       Error
	}{
		{"application/json", `{"error":{"type":"overloaded_error","message":"Busy"}}`, Error{Kind: Overloaded, Status: 200, Code: "overloaded_error", Message: "Busy"}},
		{"text/html; charset=utf-8", `<title>Sign in</title>`, Error{Kind: Broken, Status: 200, Message: "Sign in"}},
		{"text/event-stream", "data: {\"half\"", Error{Kind: Broken, Message: "the connection ended before the reply did"}},
	} {
		e := failed(t, serve(t, answer{200, map[string]string{"Content-Type": c.kind}, c.body}))
		if *e != c.want {
			t.Errorf("%s: %+v", c.kind, e)
		}
	}
}
