package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Result is what a server answered to a call.
type Result struct {
	Text string
	// Files are the pictures, sounds and other files, in their order.
	Files []File
	// Failed says that the tool or the server reported an error, which is Text.
	Failed bool
	// BadArguments says that the server refused the tool's name or its arguments.
	BadArguments bool
}

// File is something in a result that isn't text.
type File struct {
	Type string // its media type, as the server says
	Data []byte
	URI  string // what the server calls it, "" for a picture or a sound
}

// callKey is for the delivery of a call. It becomes that of a request only for
// the call itself: a list that the SDK asks for in between is no news of it.
type callKey struct{}

type callOnce struct {
	*delivery

	begun atomic.Bool
}

var errAgain = errors.New("the server refused it since its tools have changed. They are known now, so it can be called again")

// once lets a call through to the server a single time. The SDK would repeat
// one by itself if the server says that it was built from an old list. And no
// list is kept for later by the SDK: whoever asks wants to know it now.
func once(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if call, ok := ctx.Value(callKey{}).(*callOnce); ok && method == "tools/call" {
			if !call.begun.CompareAndSwap(false, true) {
				return nil, errAgain
			}
			ctx = context.WithValue(ctx, deliveryKey{}, call.delivery)
		}
		result, err := next(ctx, method, req)
		if list, ok := result.(*sdk.ListToolsResult); ok && err == nil {
			list.TTLMs = 0
		}
		return result, err
	}
}

// Call runs a tool with arguments that are a JSON object. alive is called for
// each sign of life. ctx ends the wait, and the server is told then. It has no
// limit of its own.
//
// What the server says of a failure is a Result. An error is an *Error, and
// only one with NotRun means that nothing was done: the call is never sent
// again.
func (c *Client) Call(ctx context.Context, tool string, arguments json.RawMessage, alive func()) (Result, error) {
	if err := c.Ready(ctx); err != nil {
		return Result{}, err
	}
	// The caller's context may end as soon as this returns, and the end of the
	// answer's stream comes a moment later. So ctx only cuts the wait for the answer.
	wait, cancel := c.during(context.WithoutCancel(ctx))
	if ctx.Err() != nil { // AfterFunc runs in another goroutine
		cancel()
	}
	letGo := context.AfterFunc(ctx, cancel)
	defer letGo()
	token := c.listenFor(alive)
	defer c.forget(token)
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}
	params := &sdk.CallToolParams{Name: tool, Arguments: arguments}
	params.SetProgressToken(token)

	d := &delivery{over: wait.Done()}
	result, err := c.session.CallTool(context.WithValue(wait, callKey{}, &callOnce{delivery: d}), params)
	defer c.afterCall()
	if err == nil {
		soon(cancel)
		r := resultOf(result)
		if r.Failed { // what a tool that worked says is its own, and stays as it is
			r.clean(c.clean)
		}
		return r, nil
	}
	defer cancel()
	wrong := c.server.wrong(d, err)
	if ctx.Err() != nil {
		wrong.Text, wrong.Said, wrong.cause = "it was called off", "", context.Cause(ctx)
		if !wrong.NotRun {
			c.check(c.lifetime) //nolint:contextcheck // it goes on after the call
		}
		return Result{}, wrong
	}
	if errors.Is(err, errAgain) {
		wrong.NotRun, wrong.Text = true, errAgain.Error()
		return Result{}, wrong
	}
	if answer := said(err); answer != nil && wrong.Status == 0 {
		return Result{
			Text: c.clean.Replace(answer.Message), Failed: true, BadArguments: answer.Code == jsonrpc.CodeInvalidParams,
		}, nil
	}
	if why := c.why(); why != nil && wrong.Text == context.Canceled.Error() {
		wrong.Text, wrong.cause = why.Error(), why
	}
	if wrong.NotRun && wrong.Status > 0 && errors.Is(c.why(), errLost) {
		// It isn't sent again from here, as no call ever is. But it would work.
		wrong.Text += ". The server seems to have forgotten the connection, so that was ended, and the same call can be made again over a new one"
	}
	return Result{}, c.told(wrong)
}

// Ready returns when a call can go to the server. After one that was given up it
// first has to be known that the server still answers. Call does that too, but
// this is no part of the time that the server takes. The error is an *Error.
func (c *Client) Ready(ctx context.Context) error {
	c.mu.Lock()
	checking := c.checking
	c.mu.Unlock()
	if checking != nil {
		select {
		case <-checking:
		case <-ctx.Done():
			return &Error{Text: "it was called off", NotRun: true, cause: context.Cause(ctx)}
		}
	}
	if why := c.why(); why != nil {
		return c.told(&Error{Text: why.Error(), NotRun: true, cause: why})
	}
	return nil
}

// why says what has ended the connection.
func (c *Client) why() error { return context.Cause(c.lifetime) }

// afterCall is a good moment to ask again for a list that could not be had.
func (c *Client) afterCall() {
	c.mu.Lock()
	stale := c.stale && !c.asking
	c.mu.Unlock()
	if stale && c.lifetime.Err() == nil {
		c.noticed()
	}
}

// listenFor gives the token under which the server reports on a call.
func (c *Client) listenFor(alive func()) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	token := "call-" + strconv.Itoa(c.calls)
	if alive != nil {
		c.alive[token] = alive
	}
	return token
}

func (c *Client) forget(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.alive, token)
}

// progress is a sign of life of a call. What reads the server's messages brings
// it, so a panic must not get out.
func (c *Client) progress(token string) {
	c.mu.Lock()
	alive := c.alive[token]
	c.mu.Unlock()
	if alive == nil {
		return
	}
	defer func() { _ = recover() }()
	alive()
}

func resultOf(answer *sdk.CallToolResult) Result {
	if answer.NeedsInput() {
		return Result{Text: "The server wants to ask the user something first, and that is not possible here.", Failed: true}
	}
	result := Result{Failed: answer.IsError}
	var texts []string
	for _, content := range answer.Content {
		switch content := content.(type) {
		case *sdk.TextContent:
			texts = append(texts, content.Text)
		case *sdk.ImageContent:
			result.Files = append(result.Files, File{Type: content.MIMEType, Data: content.Data})
		case *sdk.AudioContent:
			result.Files = append(result.Files, File{Type: content.MIMEType, Data: content.Data})
		case *sdk.ResourceLink:
			texts = append(texts, linkText(content))
		case *sdk.EmbeddedResource:
			switch resource := content.Resource; {
			case resource == nil:
			case resource.Blob != nil:
				result.Files = append(result.Files, File{resource.MIMEType, resource.Blob, resource.URI})
			default:
				texts = append(texts, resource.URI+":\n"+resource.Text)
			}
		default: // the others are for what this client doesn't offer
			texts = append(texts, fmt.Sprintf("[something of the type %T]", content))
		}
	}
	result.Text = strings.Join(texts, "\n")
	switch data := answer.StructuredContent; {
	case data == nil:
	case strings.TrimSpace(result.Text) == "":
		result.Text = string(encode(data))
	case !repeats(texts, data):
		// A server should give the same as text. One that gives a summary there has
		// the rest only here.
		result.Text += "\n" + string(encode(data))
	}
	return result
}

// clean takes secrets out of all that a result says.
func (r *Result) clean(secrets blank) {
	r.Text = secrets.Replace(r.Text)
	for i := range r.Files {
		f := &r.Files[i]
		f.Type, f.URI = secrets.Replace(f.Type), secrets.Replace(f.URI)
	}
}

// repeats says whether texts have all that is in data. Some libraries wrap what
// a tool gives into an object with the one field result, and make a text of each
// item of a list.
func repeats(texts []string, data any) bool {
	if says(texts, data) {
		return true
	}
	wrap, ok := data.(map[string]any)
	if !ok {
		return false
	}
	inner, ok := wrap["result"]
	return len(wrap) == 0 || ok && len(wrap) == 1 && says(texts, inner)
}

func says(texts []string, data any) bool {
	same := func(text string, data any) bool {
		if one, ok := data.(string); ok && one == text {
			return true
		}
		var read any
		d := json.NewDecoder(strings.NewReader(text))
		d.UseNumber() // as the SDK has read data
		return d.Decode(&read) == nil && !d.More() && reflect.DeepEqual(read, data)
	}
	if slices.ContainsFunc(texts, func(text string) bool { return same(text, data) }) || same(strings.Join(texts, "\n"), data) {
		return true
	}
	list, ok := data.([]any)
	return ok && slices.EqualFunc(texts, list, same)
}

// linkText names a file that the server has, for whoever can get it.
func linkText(link *sdk.ResourceLink) string {
	name := link.Title
	if name == "" {
		name = link.Name
	}
	text := name + ": " + link.URI
	if link.Description != "" {
		text += " (" + link.Description + ")"
	}
	return text
}
