// Package mcptest is a tool server for tests that does what it is told, also
// what no server should do. It runs as a program or behind an HTTP address, and
// it speaks the protocol by itself, independently of the client.
package mcptest

import (
	"cmp"
	"context"
	"encoding/json"
	"strconv"
	"sync"
)

// The versions of the protocol's two eras.
const (
	OldVersion = "2025-11-25"
	NewVersion = "2026-07-28"
)

// Script says how a server behaves. The zero Script speaks both eras and does
// everything right. The rest is up to its tools: see Tools.
type Script struct {
	Era        string // "old" or "new" for a server that knows only that one
	Extra      int    // how many tools it has besides its own: extra_1 and so on
	Page       int    // how many of them it gives at a time; 0 is all
	About      string // its instructions
	More       string // a JSON list of tools that stand before its own and do nothing
	RefuseInit string // why it refuses initialize, even on an old server
	Mute       string // a method that it never answers
	Endless    bool   // its list of tools has no last page
	Restive    bool   // it says with each list that its tools have changed
	Flood      string // a method that it sends without an end, "ping" as a request; it writes "flooded" at the 50,000th

	// Only of a program:
	Rubbish  string // it prints that first
	Weep     string // it writes that to its error output
	Exit     int    // it ends at once with this code; 0 is for not at all
	Stubborn bool   // neither the end of its input nor a polite signal ends it

	// Only over HTTP:
	JSON      bool // it answers with JSON where it can, and has no stream to listen to
	Sessions  bool // it gives each connection an id and wants it back
	Forgetful bool // it says 400 of a session that is gone, and not 404

	Journal string // the address of a journal for a program
}

// Tools are the names of a server's own.
//
//   - echo gives its text back, and count the number of calls so far
//   - fail reports an error, and refuse is a call that the protocol says no to
//   - wait gives its number of signs of life and then never an answer
//   - slow gives them too, and its answer right after
//   - hang makes the server silent for good, whatever it is asked
//   - die ends the server in the middle of the call
//   - rubbish prints what is no message before its answer
//   - flood sends an answer without an end
//   - child starts a program and gives its number
//   - grow adds the tool extra, and says so unless quiet is true
//   - pictures gives one of each kind of content
//   - data gives only structured content
//   - ask wants something of the user first
//   - env gives a variable of its environment
var Tools = []string{
	"echo", "count", "fail", "refuse", "wait", "slow", "hang", "die", "rubbish", "flood",
	"child", "grow", "pictures", "data", "ask", "env",
}

type object = map[string]any

// message is one of the protocol's, in either direction.
type message struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// line is the way back for what one request brings about.
type line interface {
	// send gives the client a message that belongs to the request.
	send(message any)
	// raw writes something that is no message, or not a whole one.
	raw(text string)
	// die ends the server, or at least the connection.
	die()
}

// core is a server without its way to the client.
type core struct {
	script Script
	write  func(line string) // to the journal
	silent chan struct{}     // closed when it hangs

	mu        sync.Mutex
	calls     int
	grown     int
	listeners map[int]func(message any)
	next      int
	hang      sync.Once
}

func newCore(script Script, write func(string)) *core {
	return &core{script: script, write: write, silent: make(chan struct{}), listeners: map[int]func(any){}}
}

func encode(message any) []byte {
	text, err := json.Marshal(message)
	if err != nil {
		panic(err) // it is this package's own
	}
	return text
}

func answer(id json.RawMessage, result any) object {
	return object{"jsonrpc": "2.0", "id": id, "result": result}
}

func refusal(id json.RawMessage, code int, text string, data any) object {
	e := object{"code": code, "message": text}
	if data != nil {
		e["data"] = data
	}
	return object{"jsonrpc": "2.0", "id": id, "error": e}
}

// handle does what a request asks for. ctx is done when nobody wants to know
// any more.
func (c *core) handle(ctx context.Context, m message, back line) {
	select {
	case <-c.silent:
		return
	default:
	}
	if m.Method != "tools/call" {
		c.write(m.Method)
	}
	if m.Method == c.script.Mute {
		<-ctx.Done()
		return
	}
	about := object{
		"capabilities": object{"tools": object{"listChanged": true}},
		"serverInfo":   object{"name": "meadow", "version": "1"},
		"instructions": c.script.About,
	}
	switch {
	case m.Method == "initialize" && c.script.RefuseInit != "":
		back.send(refusal(m.ID, -32000, c.script.RefuseInit, nil))
	case m.Method == "initialize" && c.script.Era != "new":
		about["protocolVersion"] = OldVersion
		back.send(answer(m.ID, about))
	case m.Method == "initialize":
		back.send(refusal(m.ID, -32022, "unsupported protocol version", object{"supported": []string{NewVersion}}))
	case m.Method == "server/discover" && c.script.Era != "old":
		about["supportedVersions"] = []string{NewVersion}
		about["resultType"] = "complete"
		back.send(answer(m.ID, about))
	case m.Method == "subscriptions/listen" && c.script.Era != "old":
		c.subscribe(ctx, m, back)
	case m.Method == "tools/list":
		c.list(m, back)
	case m.Method == "tools/call":
		c.call(ctx, m, back)
	case m.Method == "ping":
		back.send(answer(m.ID, object{}))
	default:
		back.send(refusal(m.ID, -32601, "method not found: "+m.Method, nil))
	}
}

// listen makes f get all that isn't about one request, until the function that
// it gives is called.
func (c *core) listen(f func(message any)) (stop func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	id := c.next
	c.listeners[id] = f
	if c.script.Flood != "" && len(c.listeners) == 1 {
		go c.flood()
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.listeners, id)
	}
}

// flood goes on as long as there is somebody to hear it.
func (c *core) flood() {
	for i := 1; ; i++ {
		m := object{"jsonrpc": "2.0", "method": c.script.Flood}
		if c.script.Flood == "ping" {
			m["id"] = i
		} else {
			m["params"] = object{"progressToken": "none", "progress": i, "level": "info", "data": "crumbs"}
		}
		c.mu.Lock()
		over := len(c.listeners) == 0
		for _, tell := range c.listeners {
			tell(m)
		}
		c.mu.Unlock()
		if over {
			return
		}
		if i == 50_000 {
			c.write("flooded")
		}
	}
}

func (c *core) subscribe(ctx context.Context, m message, back line) {
	about := object{"io.modelcontextprotocol/subscriptionId": m.ID}
	tell := func(method string) {
		back.send(object{"jsonrpc": "2.0", "method": method, "params": object{"_meta": about}})
	}
	stop := c.listen(func(any) { tell("notifications/tools/list_changed") })
	defer stop()
	tell("notifications/subscriptions/acknowledged")
	c.write("listening")
	<-ctx.Done()
}

// changed tells everybody that there are other tools now.
func (c *core) changed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, tell := range c.listeners {
		tell(object{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
	}
}

func (c *core) list(m message, back line) {
	c.mu.Lock()
	extra := c.script.Extra + c.grown
	c.mu.Unlock()
	var tools []any
	_ = json.Unmarshal([]byte(cmp.Or(c.script.More, "[]")), &tools) // a test sees that they are missing
	for _, name := range Tools {
		tools = append(tools, object{"name": name, "description": "It does " + name + ".", "inputSchema": schemaOf(name)})
	}
	for i := range extra {
		tools = append(tools, object{"name": "extra_" + strconv.Itoa(i+1), "title": "One more", "inputSchema": object{"type": "object"}})
	}
	var params struct{ Cursor string }
	_ = json.Unmarshal(m.Params, &params) // without one it is the first page
	from, _ := strconv.Atoi(params.Cursor)
	result := object{"resultType": "complete", "ttlMs": 3_600_000, "cacheScope": "private"}
	to := len(tools)
	if c.script.Page > 0 && from+c.script.Page < to {
		to = from + c.script.Page
		result["nextCursor"] = strconv.Itoa(to)
	}
	if c.script.Endless {
		from, to = 0, 1
		result["nextCursor"] = "0"
	}
	result["tools"] = tools[min(from, to):to]
	back.send(answer(m.ID, result))
	if c.script.Restive {
		c.changed()
	}
}

func schemaOf(tool string) any {
	text := object{"type": "string"}
	switch tool {
	case "echo":
		// A client may show the arguments in the order in which they stand here.
		return json.RawMessage(`{"type":"object","properties":{"tone":{"type":"string"},"text":{"type":"string"},"at":{"type":"integer"}},"required":["text"]}`)
	case "wait", "slow":
		return object{"type": "object", "properties": object{"signs": object{"type": "integer"}}}
	case "grow":
		return object{"type": "object", "properties": object{"quiet": object{"type": "boolean"}}}
	case "env":
		return object{"type": "object", "properties": object{"name": text}, "required": []string{"name"}}
	default:
		return object{"type": "object"}
	}
}

func textResult(text string) object {
	return object{"resultType": "complete", "content": []object{{"type": "text", "text": text}}}
}
