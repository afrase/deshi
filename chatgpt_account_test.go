package deshi

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/afrase/deshi/internal/chatgpt/chatgpttest"
)

// between sees each request first, and answers those itself that it takes.
type between struct {
	next http.RoundTripper
	do   func(*http.Request) (resp *http.Response, taken bool, err error)
}

func (b between) RoundTrip(req *http.Request) (*http.Response, error) {
	if resp, taken, err := b.do(req); taken {
		return resp, err
	}
	return b.next.RoundTrip(req)
}

// with is another program, whose requests go through do.
func (b *bakery) with(do func(*http.Request) (*http.Response, bool, error)) *bakery {
	b.t.Helper()
	c := b.config
	c.HTTP = &http.Client{Transport: between{c.HTTP.Transport, do}}
	return b.another(c)
}

// Whatever a server or the way there says, a token of it is in no event and no file.
func TestPlanTokenIsInNoError(t *testing.T) {
	for name, says := range map[string]struct {
		status int // 0: there is no answer
		body   string
	}{
		"in a reply":       {200, `data: {"type":"error","error":{"type":"invalid_request_error","message":"not TOKEN"}}` + "\n\n"},
		"as the reply":     {200, `{"error":{"message":"not TOKEN"}}`},
		"a refusal":        {400, `{"error":{"message":"not TOKEN"}}`},
		"with an escape":   {400, `{"error":{"message":"not HIDDEN"}}`},
		"a plan's":         {503, `{"error":{"code":"subscription_sharing_usage_unavailable","message":"not TOKEN","param":"TOKEN"}}`},
		"a plan's, hidden": {503, `{"error":{"code":"subscription_sharing_usage_unavailable","message":"not HIDDEN"}}`},
		"on the way":       {0, "can't send TOKEN"},
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := planned(t)
			asked := 0
			c := b.with(func(req *http.Request) (*http.Response, bool, error) {
				if !strings.HasSuffix(req.URL.Path, "/responses") {
					return nil, false, nil
				}
				asked++
				token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
				body := strings.NewReplacer("TOKEN", token, "HIDDEN", strings.ReplaceAll(token, "-", `\u002d`)).Replace(says.body)
				if says.status == 0 {
					return nil, true, errors.New(body)
				}
				header := http.Header{"X-Request-Id": {"req " + token}, "X-Should-Retry": {"false"}}
				return &http.Response{StatusCode: says.status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, true, nil
			}).onPlan()
			if err := c.fails(1); strings.Contains(err.RequestID+err.Param, chatgpttest.Crumb) {
				t.Errorf("a token is in %+v", err)
			}
			if says.status == 503 && asked != 1 {
				t.Errorf("it was asked %d times, and had said that this is no use", asked)
			}
		})
	}
}

func TestPlanSecretsOfTheSignIn(t *testing.T) {
	b, o := planned(t)
	o.Expire(false)
	other := b.with(func(req *http.Request) (*http.Response, bool, error) {
		if !strings.HasSuffix(req.URL.Path, "/oauth/token") {
			return nil, false, nil
		}
		form, err := io.ReadAll(req.Body)
		return nil, true, errors.Join(errors.New("can't send "+string(form)), err)
	})
	if _, err := other.Refresh(t.Context(), plan); err == nil || strings.Contains(err.Error(), chatgpttest.Crumb) {
		t.Errorf("got %v", err)
	}
}
