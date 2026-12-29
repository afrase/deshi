package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

const (
	methodNotFound = -32601
	invalidParams  = -32602
	headerMismatch = -32020
)

// Keep the JSON spelling of an id: 1 and "1" are different requests.
// A response echoes the server's id, never one of our own.
type message struct {
	RPC    string          `json:"jsonrpc"`
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`

	version string
	headers http.Header
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

func said(err error) *rpcError {
	answer, _ := errors.AsType[*rpcError](err)
	return answer
}

func (m message) call() bool { return m.Method != "" && m.ID != nil }

func parseMessage(data []byte) (message, bool) {
	// The server can use our id for a request of its own. A broken
	// method must not turn that request into a reply to ours.
	var envelope struct {
		message
		Method *string `json:"method"`
	}
	err := json.Unmarshal(data, &envelope)
	m := envelope.message
	if m.RPC != "2.0" {
		return message{}, false
	}
	if envelope.Method != nil {
		if *envelope.Method == "" {
			return message{}, false
		}
		m.Method = *envelope.Method
	}
	// Some servers write null for every unused field.
	if string(m.ID) == "null" {
		m.ID = nil
	}
	if string(m.Params) == "null" {
		m.Params = nil
	}
	if string(m.Result) == "null" {
		m.Result = nil
	}
	if len(m.ID) > 0 && m.ID[0] != '"' {
		id, ok := integerID(m.ID)
		if !ok {
			return message{}, false
		}
		if m.Method == "" { // echo the original spelling for a server's own requests
			m.ID = id
		}
	}
	if m.Method != "" {
		return m, err == nil && m.Error == nil && m.Result == nil
	}
	// Params alone also indicate a request with a missing or null method.
	if m.ID == nil || m.Params != nil && m.Result == nil && m.Error == nil {
		return message{}, false
	}
	// Once we know whose answer this is, leaving it out would leave
	// the caller waiting forever. A malformed answer has no usable
	// result. A server's explicit error wins over a result beside it.
	if err != nil || m.Params != nil {
		m.Error, m.Result = nil, nil
	} else if m.Error != nil {
		m.Result = nil
	}
	return m, true
}

// A server may echo 7 as 7.0 or 7e0. Move the decimal point exactly:
// rounding a fraction to the nearest float could answer the wrong call.
func integerID(raw json.RawMessage) (json.RawMessage, bool) {
	if !bytes.ContainsAny(raw, ".eE") {
		_, err := strconv.ParseInt(string(raw), 10, 64)
		return raw, err == nil
	}
	text := string(raw)
	var exponent int64
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		e, err := strconv.ParseInt(text[i+1:], 10, 32)
		if err != nil {
			return nil, false
		}
		text, exponent = text[:i], e
	}
	whole, fraction, _ := strings.Cut(text, ".")
	digits := whole + fraction
	if strings.Trim(digits, "-0") == "" {
		return json.RawMessage("0"), true
	}
	point := int64(len(whole)) + exponent
	switch {
	case point <= 0 || point > int64(len(digits))+18: // no nonzero int64 fits
		return nil, false
	case point < int64(len(digits)):
		if strings.Trim(digits[point:], "0") != "" {
			return nil, false
		}
		digits = digits[:point]
	default:
		digits += strings.Repeat("0", int(point)-len(digits))
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return strconv.AppendInt(nil, n, 10), err == nil
}

// The envelope has already been checked. Don't round integers in tool
// schemas or structured results through float64.
func unpack(data json.RawMessage, into any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(into)
}

type object = map[string]any

func (c *Client) info() object { return object{"name": c.config.Client, "version": c.config.Version} }

func (c *Client) request(method string, params object) message {
	if c.version == modern {
		meta, _ := params["_meta"].(object)
		if meta == nil {
			meta = object{}
			params["_meta"] = meta
		}
		meta["io.modelcontextprotocol/protocolVersion"] = modern
		meta["io.modelcontextprotocol/clientInfo"] = c.info()
		meta["io.modelcontextprotocol/clientCapabilities"] = object{}
	}
	return message{RPC: "2.0", ID: strconv.AppendUint(nil, c.next.Add(1), 10), Method: method, Params: encode(params), version: c.version}
}

func notification(version, method string, params object) message {
	return message{RPC: "2.0", Method: method, Params: encode(params), version: version}
}

// ask never repeats a request. A cancellation and a reply to a server's
// question each travel separately, without the delivery of the call.
func (c *Client) ask(ctx context.Context, m message, into any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.Params == nil {
		return errors.New("its arguments are not JSON")
	}
	answer, err := c.server.send(ctx, m)
	if err != nil {
		if ctx.Err() != nil && c.lifetime.Err() == nil && m.Method != "initialize" {
			c.notify(notification(m.version, "notifications/cancelled", object{"requestId": m.ID}))
		}
		return err
	}
	if answer.Error != nil {
		return answer.Error
	}
	if answer.Result == nil || unpack(answer.Result, into) != nil {
		return errors.New("the server gave an invalid answer to " + m.Method)
	}
	return nil
}

//nolint:contextcheck // the call has already been cancelled
func (c *Client) notify(m message) {
	c.guard(func() {
		ctx, cancel := context.WithTimeout(c.lifetime, replyLimit)
		defer cancel()
		_, _ = c.server.send(ctx, m)
	})
}
