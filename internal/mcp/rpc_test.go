package mcp

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/mcp/mcptest"
)

func TestInitializeRefused(t *testing.T) {
	const reason = "OVEN is not set"
	for _, w := range ways {
		t.Run(string(w), func(t *testing.T) {
			config, _ := configOf(t, w, mcptest.Script{Era: "old", RefuseInit: reason})
			c, err := Connect(t.Context(), config)
			if e := failure(t, c, err); e.Text != reason || !e.NotRun {
				t.Errorf("startup: %+v", e)
			}
		})
	}
	for _, status := range []int{400, 404, 401, 403} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			config, _, f := behind(t, mcptest.Script{})
			f.set(func(w http.ResponseWriter, _ *http.Request, body string) bool {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(body, `"method":"initialize"`) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"%s"}}`, idOf(body), reason)
				} else {
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(status)
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"no such method"}}`, idOf(body))
				}
				return true
			})
			c, err := Connect(t.Context(), config)
			e := failure(t, c, err)
			if status == 401 || status == 403 {
				if e.Status != status || len(e.Challenge) != 1 {
					t.Errorf("lost the challenge: %+v", e)
				}
			} else if e.Status != 400 || e.Said != reason || !strings.Contains(e.Text, reason) {
				t.Errorf("lost the first refusal: %+v", e)
			}
		})
	}
}

func TestNumericIDs(t *testing.T) {
	for id, want := range map[string]string{
		"7e0": "7", "700E-2": "7", "0.7e+1": "7", "1e3": "1000", "0e-1": "0",
		"9007199254740993.00": "9007199254740993", "-12.00": "-12",
		"7.0000000000000001": "", "71e-1": "", "7e9999999": "", "7e-9999999": "",
	} {
		m, ok := parseMessage([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{}}`))
		if ok != (want != "") || string(m.ID) != want {
			t.Errorf("id %s: %s, accepted: %t", id, m.ID, ok)
		}
	}
	if m, ok := parseMessage([]byte(`{"jsonrpc":"2.0","id":7.0,"method":"ping"}`)); !ok || string(m.ID) != "7.0" {
		t.Error("changed the id of a server request")
	}
}

// A call has no timeout of its own. Even a broken answer with its id must
// reach the waiter so ask can return an error instead of waiting forever.
func TestRepliesReachTheirCaller(t *testing.T) {
	for name, test := range map[string]struct{ fields, result, problem string }{
		"decimal":           {`"id":7.00,"result":{"bread":2}`, `{"bread":2}`, ""},
		"both":              {`"id":7,"result":{},"error":{"code":-32602,"message":"no flour"}`, "", "no flour"},
		"neither":           {`"id":7`, "", ""},
		"bad error":         {`"id":7,"error":"no flour"`, "", ""},
		"bad code":          {`"id":7,"error":{"code":"bad","message":"no flour"}`, "", ""},
		"unexpected params": {`"id":7,"params":{},"result":{}`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			answers := make(chan message, 1)
			p := &process{waiting: map[string]chan message{"7": answers}}
			const others = `{"jsonrpc":"2.0","id":7,"method":""}
{"jsonrpc":"2.0","id":7,"method":5}
{"jsonrpc":"2.0","id":7,"method":null,"params":{}}
{"jsonrpc":"2.0","id":"7","result":"string"}
{"jsonrpc":"2.0","id":7.0000000000000001,"result":"fraction"}
{"jsonrpc":"2.0","id":8,"result":"another"}
`
			if err := p.listen(strings.NewReader(others + `{"jsonrpc":"2.0",` + test.fields + "}\n")); !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			select {
			case m := <-answers:
				if string(m.Result) != test.result || (m.Error != nil) != (test.problem != "") || m.Error != nil && m.Error.Message != test.problem {
					t.Errorf("answer: %+v", m)
				}
			default:
				t.Error("the caller is still waiting")
			}
		})
	}
}
