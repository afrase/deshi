package api

import (
	"cmp"
	"context"
	"encoding/json"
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

// complete looks for what the list of models left out, as long as a model has no
// window or no efforts, and puts it into the list. both says that this was
// Anthropic's list already. Many servers know nothing of the other places, so
// whatever goes wrong the list stays as it is.
func (c *Connection) complete(ctx context.Context, both bool, models []Model) {
	ctx, cancel := context.WithTimeout(ctx, infoWait)
	defer cancel()
	if !both && lacking(models) {
		more, _ := c.models(ctx, MessagesHeader()) // the first list is there
		of := map[string]Model{}
		for _, m := range more {
			of[m.ID] = m
		}
		for i := range models {
			models[i].fill(of[models[i].ID])
		}
	}
	at := *c
	at.Root = "" // these paths have the version in them, or none
	at.URL = version.ReplaceAllString(strings.TrimRight(c.URL, "/"), "")
	known := map[string]*info{}
	for _, path := range infoPaths {
		if !lacking(models) {
			return
		}
		var answer struct{ Data []json.RawMessage }
		if at.Get(ctx, path, nil, http.Header{}, "data", &answer) != nil {
			continue
		}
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
}

// info is what a gateway says of a model.
type info struct {
	window, output int64 // 0: not said
	plain, thinks  bool  // a deployment doesn't reason, one does
	other          bool  // it isn't for a chat
	efforts, paths []string
	prices         *connect.Prices
	unlike         bool // two deployments have different prices
}

type infoFields struct {
	Window    count    `json:"max_input_tokens"`
	Output    count    `json:"max_output_tokens"`
	Reasoning any      `json:"supports_reasoning"` // in a *bool a "yes" would be a no
	Efforts   []string `json:"supported_reasoning_efforts"`
	Endpoints []string `json:"supported_endpoints"`
	Mode      string   `json:"mode"`

	// USD for one token.
	Input      rate `json:"input_cost_per_token"`
	Reply      rate `json:"output_cost_per_token"`
	CacheRead  rate `json:"cache_read_input_token_cost"`
	CacheWrite rate `json:"cache_creation_input_token_cost"`
	CacheHour  rate `json:"cache_creation_input_token_cost_above_1hr"`
}

// rate is a price for one token. What is none is nil.
type rate struct{ usd *float64 }

// UnmarshalJSON gives no error, as that of count.
func (r *rate) UnmarshalJSON(data []byte) error {
	r.usd = nil
	f, err := strconv.ParseFloat(strings.Trim(string(data), `" `), 64)
	if err == nil && f >= 0 && f < 1 {
		r.usd = new(math.Round(f*1e12) / 1e6) // for a million, without the dust of the multiplication
	}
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
	return !said && f.Window == 0 && f.Output == 0 && f.Efforts == nil && f.Endpoints == nil && f.Mode == "" && f.prices() == nil
}

// count is a number of tokens, in whatever way it is written. What is none is 0.
type count int64

// UnmarshalJSON gives no error, since one odd value is no reason to do without
// the others.
func (n *count) UnmarshalJSON(data []byte) error {
	*n = 0
	f, err := strconv.ParseFloat(strings.Trim(string(data), `" `), 64)
	if err == nil && f >= 1 && f < 1<<53 {
		*n = count(f)
	}
	return nil
}

// readInfo gives what the entries say, by the id of the model. A model may have
// several.
func readInfo(entries []json.RawMessage) map[string]*info {
	all := map[string]*info{}
	for _, raw := range entries {
		var e struct {
			infoFields

			Group string     `json:"model_group"`
			Name  string     `json:"model_name"`
			Info  infoFields `json:"model_info"`
		}
		_ = json.Unmarshal(raw, &e) // what doesn't fit is not said
		id := e.Group
		if id == "" {
			id = e.Name
		} else if e.Window == 0 && e.Output == 0 {
			// A group's "false" is also what the proxy writes of a model that it
			// doesn't know, which then has no limits either.
			e.Reasoning = nil
		}
		for _, f := range []infoFields{e.infoFields, e.Info} {
			if f.empty() {
				continue
			}
			if all[id] == nil {
				all[id] = &info{}
			}
			all[id].add(f)
		}
	}
	return all
}

// add takes in one more deployment. A request may go to any of them, so the
// smallest limits count.
func (i *info) add(f infoFields) {
	i.window = least(i.window, int64(f.Window), leastWindow)
	i.output = least(i.output, int64(f.Output), leastOutput)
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
	i.efforts, i.paths = shared(i.efforts, f.Efforts), shared(i.paths, f.Endpoints)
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
