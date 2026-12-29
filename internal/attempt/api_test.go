package attempt

import (
	"testing"

	"github.com/afrase/deshi/internal/log"
)

// What a server says that doesn't have an API or a model over it, and what is
// about something else.
func TestWhatRefusesAnAPI(t *testing.T) {
	a := State{Options: log.Options{API: "responses", Model: "mill/unknown model-image", Effort: "high"}}
	for name, c := range map[string]struct {
		failure log.Error
		want    bool
	}{
		"404":                    {log.Error{Kind: "not found", Status: 404, Message: "https://oven.example/v1/responses: Not Found"}, true},
		"405":                    {log.Error{Kind: "refused", Status: 405, Message: "Method Not Allowed"}, true},
		"400 of the model":       {log.Error{Kind: "refused", Status: 400, Param: "model", Message: "no"}, true},
		"a code":                 {log.Error{Kind: "not found", Status: 400, Code: "model_not_found", Message: "no"}, true},
		"in the words of a list": {log.Error{Kind: "refused", Status: 400, Message: "Unknown model: mill/unknown model-image"}, true},
		"not supported":          {log.Error{Kind: "refused", Status: 400, Message: "The model mill/unknown model-image is not supported"}, true},
		"it does not exist":      {log.Error{Kind: "refused", Status: 400, Message: "The model `mill/unknown model-image` does not exist"}, true},
		"it names another":       {log.Error{Kind: "refused", Status: 400, Message: "Reasoning effort needs /v1/chat/completions here"}, true},
		"it names this one":      {log.Error{Kind: "refused", Status: 400, Message: "This model isn't available in the Responses API"}, true},
		"an error in a 200":      {log.Error{Kind: "not found", Status: 200, Code: "model_not_found", Message: "no"}, true},

		"no server":          {log.Error{Kind: "not found", Message: "is not the address of a server"}, false},
		"another place":      {log.Error{Kind: "not found", Status: 307, Message: "It is at https://mill.example/v1/messages"}, false},
		"the key":            {log.Error{Kind: "key refused", Status: 401, Message: "Unknown model"}, false},
		"not allowed":        {log.Error{Kind: "refused", Status: 403, Message: "The model is not available"}, false},
		"overloaded":         {log.Error{Kind: "overloaded", Status: 503, Message: "The model is not available"}, false},
		"broken":             {log.Error{Kind: "server error", Status: 500, Message: "/v1/messages"}, false},
		"too long":           {log.Error{Kind: "too big", Status: 400, Message: "too long for this model"}, false},
		"a field":            {log.Error{Kind: "refused", Status: 400, Param: "include", Message: "Unknown parameter: 'include'."}, false},
		"the effort":         {log.Error{Kind: "refused", Status: 400, Message: "reasoning.effort is not supported on this model"}, false},
		"the images":         {log.Error{Kind: "refused", Status: 400, Message: "This model does not support image input"}, false},
		"a page to read":     {log.Error{Kind: "refused", Status: 400, Message: "Bad. See https://oven.example/docs/api/messages"}, false},
		"the chat":           {log.Error{Kind: "refused", Status: 400, Message: "messages.1: the user speaks twice"}, false},
		"too long, upstream": {log.Error{Kind: "refused", Status: 400, Message: "Error in chat completions: this model's maximum context length is 8192 tokens, use fewer"}, false},
		"too many tokens":    {log.Error{Kind: "refused", Status: 400, Message: "Invalid chat completion request: too many tokens in the prompt"}, false},
		"upstream lacks it":  {log.Error{Kind: "refused", Status: 400, Message: "tool_stream is not supported in /v1/chat/completions"}, false},
		"a place in it":      {log.Error{Kind: "refused", Status: 400, Param: "input[3].type", Message: "Not supported in the Responses API"}, false},
		"it lists them":      {log.Error{Kind: "refused", Status: 400, Message: "Supported endpoints: /v1/chat/completions"}, true},
		"it asks back":       {log.Error{Kind: "refused", Status: 400, Message: "Did you mean /v1/messages?"}, true},
		"where it asked":     {log.Error{Kind: "refused", Status: 400, Message: "POST /v1/chat/completions: input.3 has no output"}, false},
		"what we don't know": {log.Error{Kind: "refused", Status: 400, Message: "Bad request"}, false},
	} {
		if got := a.refusesAPI(&c.failure); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
		begun := a
		begun.begun = true
		if begun.refusesAPI(&c.failure) {
			t.Errorf("%s: also after the reply had begun", name)
		}
	}
}

// The same over Chat Completions. A model that needs another API may have it said
// in many words.
func TestWhatRefusesChatCompletions(t *testing.T) {
	a := State{Options: log.Options{API: "chat", Model: "loaf", Effort: "high"}}
	for message, want := range map[string]bool{
		"This is not a chat model and thus not supported in the v1/chat/completions endpoint. Did you mean to use v1/completions?":  true,
		"Function tools with reasoning_effort are not supported for loaf in /v1/chat/completions. Please use /v1/responses instead": true,
		"loaf is not supported by chat completions":                      true,
		"Unknown parameter: 'stream_options'.":                           false,
		"'messages.2' : property 'reasoning_content' is unsupported":     false,
		"reasoning_effort: this model does not support it":               false,
		"The model loaf does not support image input":                    false,
		"The last message of a chat completion must be from the user.":   false,
		"This model's maximum context length is 8000 tokens, you see it": false,
		"body/messages/0/content must be string":                         false,
		"/messages/3/tool_call_id: no call has this id":                  false,
		"/messages must only have known roles":                           false,
		"Use the Messages API.":                                          true,
		"Only served at /v1/messages.":                                   true,
		"This is only for /v1/responses, not for /v1/chat/completions":   true,
	} {
		if got := a.refusesAPI(&log.Error{Kind: "refused", Status: 400, Message: message}); got != want {
			t.Errorf("%q: got %v", message, got)
		}
	}
}
