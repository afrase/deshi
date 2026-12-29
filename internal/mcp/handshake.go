package mcp

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

// Try initialize first. Some older servers never answer server/discover,
// but a new one always refuses initialize.
const (
	legacy = "2025-11-25"
	modern = "2026-07-28"
)

type greeting struct {
	ProtocolVersion   string
	SupportedVersions []string
	Instructions      string
	Capabilities      struct{ Tools struct{ ListChanged bool } }
}

func (c *Client) begin(ctx context.Context) *Error {
	ctx, cancel := c.during(ctx)
	defer cancel()
	var hello greeting
	init := c.request("initialize", object{"protocolVersion": legacy, "capabilities": object{}, "clientInfo": c.info()})
	d := &delivery{}
	if err := c.ask(context.WithValue(ctx, deliveryKey{}, d), init, &hello); err != nil {
		wrong := c.server.wrong(d, err)
		if ctx.Err() != nil || wrong.refusal(err) == nil && wrong.Status != http.StatusBadRequest {
			return wrong
		}
		c.version = modern
		hello = greeting{}
		d = &delivery{}
		if err := c.ask(context.WithValue(ctx, deliveryKey{}, d), c.request("server/discover", object{}), &hello); err != nil {
			next := c.server.wrong(d, err)
			// An old server cannot explain its refusal any better over a
			// method it doesn't know. Keep the original reason and status.
			if reply := next.refusal(err); reply != nil && reply.Code == methodNotFound {
				return wrong
			}
			if next.Status != http.StatusUnauthorized && next.Status != http.StatusForbidden && wrong.Text != "" && wrong.Text != next.Text {
				next.Text = wrong.Text + "; server/discover: " + next.Text
			}
			return next
		}
		if !slices.Contains(hello.SupportedVersions, modern) {
			return unsupported()
		}
	} else {
		switch hello.ProtocolVersion {
		case legacy, "2025-06-18", "2025-03-26", "2024-11-05":
			c.version = hello.ProtocolVersion
		default:
			return unsupported()
		}
		d = &delivery{}
		if _, err := c.server.send(context.WithValue(ctx, deliveryKey{}, d), notification(c.version, "notifications/initialized", object{})); err != nil {
			return c.server.wrong(d, err)
		}
	}
	c.about = strings.TrimSpace(c.own.Replace(hello.Instructions))
	if c.version != modern || hello.Capabilities.Tools.ListChanged {
		watch := message{version: c.version}
		if c.version == modern {
			watch = c.request("subscriptions/listen", object{"notifications": object{"toolsListChanged": true}})
		}
		c.guard(func() { c.server.watch(c.lifetime, watch) })
	}
	tools, err := c.list(ctx)
	if err != nil {
		return err
	}
	c.tools = tools
	return nil
}

func unsupported() *Error {
	return &Error{Text: "the server and this client have no MCP version in common"}
}
