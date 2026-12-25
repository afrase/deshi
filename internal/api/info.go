package api

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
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

// Complete asks a gateway for what its list of models left out, if a model has
// no window, and puts it into the list. Many servers know nothing of this, so
// whatever goes wrong the list stays as it is.
func (c *Connection) Complete(ctx context.Context, header http.Header, models []Model) {
	ctx, cancel := context.WithTimeout(ctx, infoWait)
	defer cancel()
	known := map[string]*info{}
	for _, path := range infoPaths {
		if !slices.ContainsFunc(models, func(m Model) bool { return m.Window == 0 }) {
			return
		}
		var answer struct{ Data []json.RawMessage }
		if c.Get(ctx, path, nil, header, "data", &answer) != nil {
			continue
		}
		for id, i := range readInfo(answer.Data) {
			if known[id] == nil || known[id].window == 0 { // else the first knows it better
				known[id] = i
			}
		}
		for i := range models {
			if more := known[models[i].ID]; more != nil {
				more.fill(&models[i])
			}
		}
	}
}

// info is what a gateway says of a model.
type info struct {
	window, output int64 // 0: not said
	plain, thinks  bool  // a deployment doesn't reason, one does
}

type infoFields struct {
	Window    count `json:"max_input_tokens"`
	Output    count `json:"max_output_tokens"`
	Reasoning any   `json:"supports_reasoning"` // in a *bool a "yes" would be a no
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
			if _, said := f.Reasoning.(bool); !said && f.Window == 0 && f.Output == 0 {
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
