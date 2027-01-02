package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/afrase/deshi/internal/connect"
)

const (
	// infoWait is how long a list of models may be held up for more of them.
	infoWait = 5 * time.Second

	// Smaller limits are taken for a mistake, and then the model is one of which
	// they aren't known. In such a window the chat would be cut down again and
	// again, and a reply would end inside its first command.
	leastWindow = 8_000
	leastOutput = 1_000
)

// infoPaths is where LiteLLM's proxy says more of its models. The first has
// each deployment of a model. The second has one entry for all of them, with
// the largest limits, but also the models that the first only has as "oven/*".
var infoPaths = []string{"/v1/model/info", "/model_group/info"}

// complete looks for extra details while any model lacks a window or effort
// levels. If both is true, the list already uses the Anthropic format.
// These endpoints are optional, so record gaps for each model and let
// SaveListing decide whether the new list would lose known details.
func (c *Connection) complete(ctx context.Context, both bool, models []Model) {
	ctx, cancel := context.WithTimeout(ctx, infoWait)
	defer cancel()
	list := slices.Clone(models)
	if !both && lacking(models) {
		c.completeFromOther(ctx, models)
	}
	at := *c
	at.Root = "" // these paths have the version in them, or none
	at.URL = version.ReplaceAllString(strings.TrimRight(c.URL, "/"), "")
	known := map[string]*info{}
	failed, answered := false, false
	for _, path := range infoPaths {
		if !lacking(models) {
			break
		}
		var answer struct{ Data []json.RawMessage }
		if err := at.Get(ctx, path, nil, http.Header{}, "data", &answer); err != nil {
			failed = failed || !absent(err)
			continue
		}
		answered = true
		for id, i := range readInfo(answer.Data) {
			before := known[id]
			if before != nil && before.window > 0 {
				continue // the first knows it better
			}
			if before != nil && before.prices != nil {
				// Also that its deployments differ, which one entry for all can't say.
				i.prices, i.unlike = before.prices, before.unlike
			}
			known[id] = i
		}
		for i := range models {
			if more := known[models[i].ID]; more != nil {
				more.fill(&models[i])
			}
		}
	}
	for i := range models {
		m := &models[i]
		m.Gap.Vague = m.Gap.Vague || failed || answered && known[m.ID] == nil
		list[i].Gap = m.Gap
		m.Gap.Added = !reflect.DeepEqual(list[i], *m)
	}
}

// completeFromOther checks the Anthropic list for missing details.
func (c *Connection) completeFromOther(ctx context.Context, models []Model) {
	more, _, err := c.models(ctx, MessagesHeader()) // the first list is there
	of := map[string]Model{}
	for _, m := range more {
		of[m.ID] = m
	}
	for i := range models {
		m, there := of[models[i].ID]
		models[i].fill(m)
		models[i].Gap.Vague = !there && !absent(err)
	}
}

// absent reports whether the error indicates an unsupported endpoint.
func absent(err error) bool {
	e, ok := errors.AsType[*Error](err)
	if !ok {
		return false
	}
	switch e.Status {
	case http.StatusMethodNotAllowed, http.StatusGone, http.StatusNotImplemented:
		return true
	default:
		return e.Kind == NotFound
	}
}

func lacking(models []Model) bool {
	return slices.ContainsFunc(models, func(m Model) bool { return m.Window == 0 || m.Efforts == nil })
}

// fill puts in what m lacks and more has.
func (m *Model) fill(more Model) {
	m.Window, m.Output = cmp.Or(m.Window, more.Window), cmp.Or(m.Output, more.Output)
	if m.Adaptive == nil {
		m.Adaptive = more.Adaptive
	}
	if m.Efforts == nil {
		m.Efforts = more.Efforts
	}
	if m.APIs == nil && !m.Other {
		m.APIs = more.APIs
	}
	if m.Name == m.ID && more.Name != "" {
		m.Name = more.Name
	}
	m.Gap = m.Gap.Or(more.Gap)
}

// info is what a gateway says of a model.
type info struct {
	window, output int64 // 0: not said
	plain, thinks  bool  // a deployment doesn't reason, one does
	other          bool  // it isn't for a chat
	gap            connect.Gap
	efforts, paths []string
	prices         *connect.Prices
	unlike         bool // two deployments have different prices
}

type infoFields struct {
	Window    count  `json:"max_input_tokens"`
	Output    count  `json:"max_output_tokens"`
	Reasoning any    `json:"supports_reasoning"` // in a *bool a "yes" would be a no
	Efforts   texts  `json:"supported_reasoning_efforts"`
	Endpoints texts  `json:"supported_endpoints"`
	Mode      string `json:"mode"`

	// USD for one token.
	Input      rate `json:"input_cost_per_token"`
	Reply      rate `json:"output_cost_per_token"`
	CacheRead  rate `json:"cache_read_input_token_cost"`
	CacheWrite rate `json:"cache_creation_input_token_cost"`
	CacheHour  rate `json:"cache_creation_input_token_cost_above_1hr"`
}

// rate is a price for one token. What is none is nil.
type rate struct {
	usd *float64
	odd bool // it can't be read
}

// UnmarshalJSON gives no error, as that of count.
func (r *rate) UnmarshalJSON(data []byte) error {
	*r = rate{}
	f, err := strconv.ParseFloat(strings.Trim(string(data), `" `), 64)
	if err == nil && f >= 0 && f < 1 {
		r.usd = new(math.Round(f*1e12) / 1e6) // for a million, without the dust of the multiplication
	}
	r.odd = err != nil && string(data) != "null"
	return nil
}

// prices are nil if none is said. The proxy writes zeros for a model whose prices
// it doesn't know, so they aren't taken for free.
func (f infoFields) prices() *connect.Prices {
	if (f.Input.usd == nil || *f.Input.usd == 0) && (f.Reply.usd == nil || *f.Reply.usd == 0) {
		return nil
	}
	return &connect.Prices{Input: f.Input.usd, Output: f.Reply.usd, CacheRead: f.CacheRead.usd, CacheWrite: f.CacheWrite.usd, CacheWriteHour: f.CacheHour.usd}
}

// empty says that nothing is said that counts.
func (f infoFields) empty() bool {
	_, said := f.Reasoning.(bool)
	return !said && f.Window.n == 0 && f.Output.n == 0 && f.Efforts.all == nil && f.Endpoints.all == nil && f.Mode == "" && f.prices() == nil
}

// odd detects malformed fields that the JSON decoder accepts.
func (f infoFields) odd() bool {
	return supported{f.Reasoning}.odd() || f.short() || f.Window.odd || f.Output.odd ||
		f.Input.odd || f.Reply.odd || f.CacheRead.odd || f.CacheWrite.odd || f.CacheHour.odd
}

func (f infoFields) short() bool { return f.Efforts.odd || f.Endpoints.odd }

// count is a number of tokens, in whatever way it is written. What is none is 0.
type count struct {
	n   int64
	odd bool // it can't be read
}

// UnmarshalJSON gives no error, since one odd value is no reason to do without
// the others.
func (n *count) UnmarshalJSON(data []byte) error {
	*n = count{}
	f, err := strconv.ParseFloat(strings.Trim(string(data), `" `), 64)
	if err == nil && f >= 1 && f < 1<<53 {
		n.n = int64(f)
	}
	n.odd = err != nil && string(data) != "null"
	return nil
}

// readInfo combines deployments by model ID. Keep entries without details
// so we can distinguish an empty entry from a missing model.
func readInfo(entries []json.RawMessage) map[string]*info {
	all := map[string]*info{}
	for _, raw := range entries {
		var e struct {
			infoFields

			Group string     `json:"model_group"`
			Name  string     `json:"model_name"`
			Info  infoFields `json:"model_info"`
		}
		odd := json.Unmarshal(raw, &e) != nil || e.odd() || e.Info.odd() // what doesn't fit is not said
		id := e.Group
		if id == "" {
			id = e.Name
		} else if e.Window.n == 0 && e.Output.n == 0 {
			// A group's "false" is also what the proxy writes of a model that it
			// doesn't know, which then has no limits either.
			e.Reasoning = nil
		}
		if all[id] == nil {
			all[id] = &info{}
		}
		all[id].gap = all[id].gap.Or(connect.Gap{Odd: odd, Short: e.short() || e.Info.short()})
		for _, f := range []infoFields{e.infoFields, e.Info} {
			if !f.empty() {
				all[id].add(f)
			}
		}
	}
	return all
}

// add takes in one more deployment. A request may go to any of them, so the
// smallest limits count.
func (i *info) add(f infoFields) {
	i.window = least(i.window, f.Window.n, leastWindow)
	i.output = least(i.output, f.Output.n, leastOutput)
	if yes, ok := f.Reasoning.(bool); ok {
		i.thinks = i.thinks || yes
		i.plain = i.plain || !yes
	}
	i.other = i.other || otherMode(f.Mode)
	if p := f.prices(); p != nil {
		// Nobody knows which deployment answers.
		i.unlike = i.unlike || i.prices != nil && !reflect.DeepEqual(i.prices, p)
		i.prices = p
	}
	i.efforts, i.paths = shared(i.efforts, f.Efforts.all), shared(i.paths, f.Endpoints.all)
}

// shared gives what both lists have. nil is one that nobody gave.
func shared(known, more []string) []string {
	switch {
	case known == nil:
		return more
	case more == nil:
		return known
	default:
		return slices.DeleteFunc(slices.Clone(known), func(s string) bool { return !slices.Contains(more, s) })
	}
}

func least(known, more, bound int64) int64 {
	if more < bound || known > 0 && known < more {
		return known
	}
	return more
}

// fill puts in what the model lacks.
func (i *info) fill(m *Model) {
	m.Gap = m.Gap.Or(i.gap)
	if m.Window == 0 || m.Output == 0 {
		m.Window = cmp.Or(m.Window, i.window)
		m.Output = cmp.Or(m.Output, i.output)
		// Some servers refuse a request if the chat and the longest reply don't
		// fit together. With a reply of more than a quarter of the window that
		// would be long before the chat counts as full.
		if m.Window > 0 {
			m.Output = min(m.Output, m.Window/4)
		}
	}
	if m.Efforts == nil {
		m.Efforts = i.efforts
	}
	if m.Prices == nil && !i.unlike {
		m.Prices = i.prices
	}
	if m.APIs == nil {
		var other bool
		m.APIs, other = apisOf(i.paths)
		m.Other = m.Other || other || i.other
	}
	if !i.plain || i.thinks {
		return
	}
	if m.Adaptive == nil {
		m.Adaptive = new(bool)
	}
	if m.Efforts == nil {
		m.Efforts = []string{}
	}
}
