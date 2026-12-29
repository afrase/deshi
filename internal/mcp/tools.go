package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"
)

// Tool is one tool of a server.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // of its arguments, a JSON Schema; nil if the server gave none
	headers     bindings        // schema paths for Mcp-Param-* headers
}

const (
	maxPages = 1000
	maxTools = 16 << 20 // all that a server says of its tools, in bytes
)

// Tools gives those of the server as it last told them. It answers from memory:
// a server that says that they have changed is asked at once.
func (c *Client) Tools() []Tool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.tools)
}

// Refresh asks the server for its tools now, which some change without a word.
func (c *Client) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, listLimit)
	defer cancel()
	tools, err := c.list(ctx)
	if err != nil {
		return c.told(err)
	}
	c.have(tools)
	return nil
}

// have keeps the tools, and tells the caller if they are others than before.
func (c *Client) have(tools []Tool) {
	c.mu.Lock()
	changed := !reflect.DeepEqual(c.tools, tools)
	c.tools = tools
	c.mu.Unlock()
	if changed && c.config.Changed != nil {
		c.guard(c.config.Changed)
	}
}

// list asks for all pages of the list.
func (c *Client) list(ctx context.Context) ([]Tool, *Error) {
	ctx, cancel := c.during(ctx)
	defer soon(cancel)

	var tools []Tool
	params := object{}
	size := 0
	for range maxPages {
		var page struct {
			Tools []struct {
				Name, Title, Description string
				InputSchema              any
			}
			NextCursor string
		}
		d := &delivery{}
		err := c.ask(context.WithValue(ctx, deliveryKey{}, d), c.request("tools/list", params), &page)
		if err != nil {
			wrong := c.server.wrong(d, err)
			if answer := wrong.refusal(err); answer != nil && answer.Code == methodNotFound {
				return nil, nil // it has none, and says so in its own way
			}
			if ctx.Err() != nil {
				wrong.Text, wrong.cause = "it did not give the list of its tools in time", context.Cause(ctx)
			}
			return nil, wrong
		}
		for _, t := range page.Tools {
			headers, ok := headersOf(t.InputSchema)
			if !ok {
				continue
			}
			tool := Tool{headers: headers, Name: t.Name, Description: c.own.Replace(cmp.Or(t.Description, t.Title)), Schema: schemaOf(c.unkeyed(t.InputSchema))}
			size += len(tool.Name) + len(tool.Description) + len(tool.Schema)
			if t.Name != "" && !slices.ContainsFunc(tools, func(other Tool) bool { return other.Name == t.Name }) {
				tools = append(tools, tool)
			}
		}
		if size > maxTools {
			return nil, &Error{Text: fmt.Sprintf("the list of its tools has more than %d MiB", maxTools>>20)}
		}
		if page.NextCursor == "" {
			return tools, nil
		}
		params = object{"cursor": page.NextCursor}
	}
	return nil, &Error{Text: "the list of its tools has no end"}
}

// schemaOf keeps the order used in chat notes: required arguments in the
// order the server requires them, then the others by name.
func schemaOf(schema any) json.RawMessage {
	fields, ok := schema.(map[string]any)
	if !ok {
		return encode(schema)
	}
	properties, _ := fields["properties"].(map[string]any)
	required, _ := fields["required"].([]any)
	if len(properties) == 0 || len(required) == 0 {
		return encode(schema)
	}
	var names []string
	for _, name := range required {
		if name, ok := name.(string); ok && !slices.Contains(names, name) && has(properties, name) {
			names = append(names, name)
		}
	}
	fields["properties"] = inOrder(properties, names)
	return encode(fields)
}

func has(m map[string]any, name string) bool {
	_, ok := m[name]
	return ok
}

// inOrder writes an object with some of its names first.
func inOrder(object map[string]any, first []string) json.RawMessage {
	names := slices.Clone(first)
	for name := range object {
		if !slices.Contains(first, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names[len(first):])
	var b bytes.Buffer
	for i, name := range names {
		b.WriteString([]string{"{", ","}[min(i, 1)])
		b.Write(encode(name))
		b.WriteByte(':')
		b.Write(encode(object[name]))
	}
	b.WriteByte('}')
	return b.Bytes()
}

// encode writes what was read from JSON as JSON again, without the escapes that
// are for a web page. nil gives nil.
func encode(value any) json.RawMessage {
	if value == nil {
		return nil
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(value); err != nil {
		return nil
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// noticed is called when the server's tools may have changed.
func (c *Client) noticed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stale = true
	if !c.asking {
		c.asking = true
		c.guard(func() { c.catchUp(c.lifetime) })
	}
}

// catchUp asks for the list as long as the server says that it has changed. The
// waits between get longer, since some say so each time that they are asked.
func (c *Client) catchUp(ctx context.Context) {
	select {
	case <-c.begun: // a server may say so before it has told its tools at all
	case <-ctx.Done():
		return
	}
	for pause := firstPause; c.isStale(); pause = min(2*pause, maxPause) {
		if err := c.Refresh(ctx); err != nil {
			// The end of the next call is a better moment.
			c.mu.Lock()
			c.stale, c.asking = true, false
			c.mu.Unlock()
			return
		}
		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

// isStale says whether the server has to be asked. If not, nobody asks any more
// from now on.
func (c *Client) isStale() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asking = c.stale
	c.stale = false
	return c.asking
}

var errHangs = errors.New("the server gave no answer after a call was given up")

// check asks a server for its list after a call that was given up. One that
// can't give it hangs, and is ended: the next call starts it anew. A call has to
// wait for the outcome.
func (c *Client) check(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.checking != nil || ctx.Err() != nil {
		return
	}
	done := make(chan struct{})
	c.checking = done
	c.guard(func() {
		defer func() {
			c.mu.Lock()
			c.checking = nil
			c.mu.Unlock()
			close(done)
		}()
		ctx, cancel := context.WithTimeout(ctx, checkLimit)
		defer cancel()
		switch tools, err := c.list(ctx); {
		case err == nil:
			c.have(tools)
		case !err.answered:
			c.finish(errHangs)
		}
	})
}
