package engine

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// OpenAI's own words say which limit it is. They come as an answer or inside a reply,
// with no form that OpenAI documents, and are no reason to ask again in any.
func TestPlanLimitSaysWhatOpenAISays(t *testing.T) {
	const (
		code  = "subscription_sharing_usage_limit_exceeded"
		ours  = "ChatGPT reported a usage limit for Deshi"
		link  = ". See " + ChatGPTUsage
		daily = ours + ". OpenAI says: The daily limit is reached" + link
	)
	long := strings.Repeat("rye ", 73) // the cut at 300 bytes goes through what comes next
	for name, c := range map[string]struct {
		fields string // of the error, beside its code
		says   string
	}{
		"words":              {`,"message":"The daily limit is reached."`, daily},
		"no period":          {`,"message":"The daily limit is reached"`, daily},
		"no words":           {``, ours + link},
		"null":               {`,"message":null,"param":null`, ours + link},
		"only the code":      {`,"message":"` + code + `"`, ours + link},
		"another form":       {`,"message":{"raw":"flour"},"param":7`, ours + link},
		"an odd field":       {`,"param":["input"],"message":"The daily limit is reached."`, daily},
		"lines and controls": {`,"message":"The\r\n daily\u0007 \u202elimit is\u200b reached."`, daily},
		"a token":            {`,"message":"Not TOKEN."`, ours + ". OpenAI says: Not [key]" + link},
		"a hidden token":     {`,"message":"Not HIDDEN."`, ours + ". OpenAI says: Not [key]" + link},
		"a split token":      {`,"message":"Not SPLIT."`, ours + ". OpenAI says: Not [key]" + link},
		"long":               {`,"message":"` + strings.Repeat("r", 5000) + `"`, ours + ". OpenAI says: " + strings.Repeat("r", 300) + ".." + link},
		"a token at the cut": {`,"message":"` + long + `TOKEN and more"`, ours + ". OpenAI says: " + long + "[key] an.." + link},
	} {
		said := `{"code":"` + code + `"` + c.fields + `}`
		for way, answer := range map[string]struct {
			status int
			body   string
		}{
			"refused":         {429, `{"error":` + said + `,"request_id":"req_TOKEN"}`},
			"failed":          {200, `data: {"type":"response.failed","request_id":"req_TOKEN","response":{"status":"failed","error":` + said + "}}\n\n"},
			"an event":        {200, `data: {"type":"error","request_id":"req_TOKEN",` + said[1:] + "\n\n"},
			"inside an event": {200, `data: {"type":"error","request_id":"req_TOKEN","error":` + said + "}\n\n"},
		} {
			t.Run(name+", "+way, func(t *testing.T) {
				b, _ := planned(t)
				asked := 0
				err := b.with(func(req *http.Request) (*http.Response, bool, error) {
					if !strings.HasSuffix(req.URL.Path, "/responses") {
						return nil, false, nil
					}
					asked++
					token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
					body := strings.NewReplacer(
						"TOKEN", token, "HIDDEN", strings.ReplaceAll(token, "-", `\u002d`), "SPLIT", strings.ReplaceAll(token, "-", `-\u200b`),
					).Replace(answer.body)
					header := http.Header{"Retry-After": {"120"}}
					return &http.Response{StatusCode: answer.status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, true, nil
				}).onPlan().fails(1)
				want := Error{Kind: KindNoMoney, Code: code, Message: c.says, RequestID: "req_[key]"}
				if answer.status != http.StatusOK { // the header of a reply says nothing of an error in it
					want.Status, want.RetryAfter = answer.status, 2*time.Minute
				}
				if *err != want {
					t.Errorf("got  %+v\nwant %+v", *err, want)
				}
				if asked != 1 {
					t.Errorf("it was asked %d times", asked)
				}
			})
		}
	}
}
