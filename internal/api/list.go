package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/afrase/deshi/internal/connect"
)

// MessagesVersion is the version of Anthropic's API, which its servers want to
// be told.
const MessagesVersion = "2026-10-21"

// MessagesHeader gives the headers that a request to Anthropic's API has beside
// the key.
func MessagesHeader() http.Header { return http.Header{"Anthropic-Version": {MessagesVersion}} }

// List asks a server for its models, and finds out where its paths begin.
//
// Nobody knows beforehand what kind of server it is. The lists of the two
// families of APIs have the same path. So it is asked in the way of the one and,
// if that gives nothing, of the other. A gateway may have both and say other
// things in each, so what the first list left out is looked up in the second,
// and then where gateways keep it. That takes a few seconds at most, and is no
// error if it isn't there.
func (c *Connection) List(ctx context.Context) (connect.Listing, error) {
	var failed error
	for _, form := range []connect.KeyForm{connect.KeyBearer, connect.KeyHeader} {
		for _, root := range c.roots() {
			at := *c
			at.KeyForm, at.Root = form, root
			header := http.Header{}
			if form == connect.KeyHeader {
				header = MessagesHeader()
			}
			models, err := at.models(ctx, header)
			if err != nil {
				if ctx.Err() != nil || !mayBeElsewhere(err) {
					return connect.Listing{}, err
				}
				if e, ok := errors.AsType[*Error](failed); !ok || e.Kind == NotFound {
					failed = err // that a path isn't there says the least
				}
				continue
			}
			at.complete(ctx, form == connect.KeyHeader, models)
			// A caller who gave up wants no list with half of the limits. One whose
			// time is up still gets the list, which was there in time.
			if errors.Is(ctx.Err(), context.Canceled) {
				return connect.Listing{}, ctx.Err()
			}
			return connect.Listing{Root: &root, Key: form, Models: known(models)}, nil
		}
	}
	return connect.Listing{}, failed
}

// roots gives what may stand in front of the paths, the connection's own first.
func (c *Connection) roots() []string {
	roots := Roots(c.URL)
	slices.SortStableFunc(roots, func(a, b string) int {
		if a == c.Root {
			return -1
		}
		if b == c.Root {
			return 1
		}
		return 0
	})
	return roots
}

// mayBeElsewhere says whether the same server may answer another path or another
// header.
func mayBeElsewhere(err error) bool {
	e, ok := errors.AsType[*Error](err)
	if !ok {
		return false
	}
	switch e.Kind {
	case Unreachable, Certificate, NoKey, RateLimit, Overloaded:
		return false
	default:
		return true
	}
}

// known gives the models as a connection keeps them, without those that aren't
// for a chat.
func known(models []Model) []connect.Model {
	var all []connect.Model
	for _, m := range models {
		if !m.Other {
			all = append(all, connect.Model{
				ID: m.ID, Name: m.Name, Limits: connect.Limits{Window: m.Window, Output: m.Output},
				APIs: m.APIs, Adaptive: m.Adaptive, Efforts: m.Efforts, Prices: m.Prices,
			})
		}
	}
	return all
}

// models asks for a whole list, page by page.
func (c *Connection) models(ctx context.Context, header http.Header) ([]Model, error) {
	var models []Model
	query := url.Values{}
	if header.Get("Anthropic-Version") != "" { // else it is a field that nobody knows
		query.Set("limit", "1000")
	}
	for range 200 { // a server whose list never ends is broken
		var page struct {
			Data    []json.RawMessage
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := c.Get(ctx, "/models", query, header, "data", &page); err != nil {
			return nil, err
		}
		for _, raw := range page.Data {
			if m := readModel(raw); m.ID != "" {
				models = append(models, m)
			}
		}
		if !page.HasMore || page.LastID == "" {
			break
		}
		query.Set("after_id", page.LastID)
	}
	return models, nil
}

// listed has the fields by which servers say something of a model. Each server
// has only some of them.
type listed struct {
	ID      string
	Name    string
	Display string `json:"display_name"`
	Mode    string // of LiteLLM: chat, embedding and so on

	Input   count `json:"max_input_tokens"`  // Anthropic, LiteLLM
	Context count `json:"context_length"`    // OpenRouter
	Length  count `json:"max_model_len"`     // vLLM
	Output  count `json:"max_output_tokens"` // LiteLLM
	Tokens  count `json:"max_tokens"`        // Anthropic
	Top     struct {
		Output count `json:"max_completion_tokens"`
	} `json:"top_provider"` // OpenRouter

	Supported []string `json:"supported_endpoints"` // LiteLLM
	Endpoints []string // OpenRouter

	Parameters []string `json:"supported_parameters"` // OpenRouter
	Reasoning  struct {
		Efforts []string `json:"supported_efforts"`
	}
	Capabilities json.RawMessage // Anthropic; it may have any form on a compatible server
}

func readModel(raw json.RawMessage) Model {
	var l listed
	_ = json.Unmarshal(raw, &l) // what doesn't fit is not said
	var can capabilities
	_ = json.Unmarshal(l.Capabilities, &can)
	m := Model{
		ID: l.ID, Name: cmp.Or(l.Display, l.Name, l.ID),
		Window: int64(cmp.Or(l.Input, l.Context, l.Length)), Output: int64(cmp.Or(l.Output, l.Tokens, l.Top.Output)),
		Adaptive: can.adaptive(), Efforts: can.efforts(),
	}
	switch {
	case l.Reasoning.Efforts != nil:
		m.Efforts = l.Reasoning.Efforts
	case l.Parameters != nil && !slices.Contains(l.Parameters, "reasoning_effort"):
		m.Efforts = []string{}
	}
	m.APIs, m.Other = apisOf(append(l.Supported, l.Endpoints...))
	if m.APIs == nil && (m.Adaptive != nil || can.efforts() != nil) {
		m.APIs = []connect.API{connect.Messages} // in whose terms it is described
	}
	m.Other = m.Other || otherMode(l.Mode)
	return m
}

// paths are where the three APIs are, below the root.
var paths = []struct {
	api  connect.API
	path string
}{{connect.Responses, "/responses"}, {connect.Messages, "/messages"}, {connect.Chat, "/chat/completions"}}

// apisOf reads a list of paths. other says that it has none of the three APIs.
func apisOf(endpoints []string) (apis []connect.API, other bool) {
	for _, p := range paths {
		if slices.ContainsFunc(endpoints, func(e string) bool { return strings.HasSuffix("/"+strings.TrimRight(e, "/"), p.path) }) {
			apis = append(apis, p.api)
		}
	}
	return apis, len(endpoints) > 0 && apis == nil
}

func otherMode(mode string) bool { return mode != "" && mode != "chat" && mode != "responses" }
