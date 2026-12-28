package fake

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// listModels answers GET /v1/models as a client of OpenAI's APIs asks for it. It
// has little more than the ids. Where a model may be asked is said as LiteLLM's
// proxy does it.
func (s *Server) listModels(w http.ResponseWriter) {
	s.mu.Lock()
	models := s.models
	s.mu.Unlock()
	if models == nil {
		writeProblem(w, &problem{status: http.StatusNotFound, kind: "not_found_error", message: "Not found"})
		return
	}
	data := []object{}
	for _, m := range models {
		entry := object{"id": m.ID, "object": "model", "created": 1, "owned_by": "bakery"}
		if m.APIs != nil && !m.Silent {
			var paths []string
			for _, api := range m.APIs {
				paths = append(paths, "/v1/"+api)
			}
			entry["supported_endpoints"] = paths
		}
		data = append(data, entry)
	}
	writeJSON(w, http.StatusOK, object{"object": "list", "data": data})
}

// listMessagesModels answers it in the form of Anthropic's API, a page at a time.
func (s *Server) listMessagesModels(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	models := s.models
	s.mu.Unlock()
	if models == nil {
		writeProblem(w, &problem{status: http.StatusNotFound, kind: "not_found_error", message: "Not found"})
		return
	}
	page, more := pageOf(models, r.URL.Query())
	data := []object{}
	for _, m := range page {
		data = append(data, messagesModel(m))
	}
	list := object{"data": data, "has_more": more, "first_id": nil, "last_id": nil}
	if len(page) > 0 {
		list["first_id"], list["last_id"] = page[0].ID, page[len(page)-1].ID
	}
	writeJSON(w, http.StatusOK, list)
}

func pageOf(models []Model, query url.Values) (page []Model, more bool) {
	if after := query.Get("after_id"); after != "" {
		i := slices.IndexFunc(models, func(m Model) bool { return m.ID == after })
		models = models[i+1:]
	}
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil || limit < 1 {
		limit = 20
	}
	return models[:min(limit, len(models))], len(models) > limit
}

func messagesModel(m Model) object {
	if m.Silent {
		return object{"type": "model", "id": m.ID, "display_name": cmp.Or(m.Name, m.ID)}
	}
	effort := object{"supported": len(m.Efforts) > 0}
	for _, e := range []string{"low", "medium", "high", "xhigh", "max"} {
		effort[e] = object{"supported": slices.Contains(m.Efforts, e)}
	}
	out := object{
		"type": "model", "id": m.ID, "display_name": cmp.Or(m.Name, m.ID), "max_input_tokens": nil, "max_tokens": nil,
		"capabilities": object{
			"effort": effort,
			"thinking": object{
				"supported": m.Adaptive,
				"types":     object{"adaptive": object{"supported": m.Adaptive}},
			},
		},
	}
	if m.Window > 0 {
		out["max_input_tokens"] = m.Window
	}
	if m.Output > 0 {
		out["max_tokens"] = m.Output
	}
	return out
}

// modelInfo answers GET for one of the forms of Info.
func (s *Server) modelInfo(w http.ResponseWriter, r *http.Request, form Info) {
	s.mu.Lock()
	models, forms := s.models, s.info
	s.mu.Unlock()
	if !slices.Contains(forms, form) {
		http.NotFound(w, r)
		return
	}
	data := []object{}
	for _, m := range models {
		data = append(data, m.info(form))
	}
	writeJSON(w, http.StatusOK, object{"data": data})
}

func (m Model) info(form Info) object {
	info := object{
		"max_input_tokens": nil, "max_output_tokens": nil, "mode": "chat",
		"supports_reasoning": m.Adaptive || len(m.Efforts) > 0,
	}
	// The real one writes them as floats among the groups.
	point := map[Info]string{InfoGroups: ".0"}[form]
	if m.Window > 0 {
		info["max_input_tokens"] = json.RawMessage(strconv.FormatInt(m.Window, 10) + point)
	}
	if m.Output > 0 {
		info["max_output_tokens"] = json.RawMessage(strconv.FormatInt(m.Output, 10) + point)
	}
	for name, usd := range m.Costs {
		info[name] = usd
	}
	if form == InfoDeployments {
		return object{"model_name": m.ID, "litellm_params": object{"model": "oven/" + m.ID}, "model_info": info}
	}
	info["model_group"], info["model_name"] = m.ID, cmp.Or(m.Name, m.ID)
	return info
}
