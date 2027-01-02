package api

import "encoding/json"

// texts keeps nonempty strings. Only an explicit empty list gives a
// non-nil empty slice, which can mean the model takes no effort setting.
type texts struct {
	all   []string
	odd   bool // invalid list or entry
	blank bool // nonempty list with no usable strings
}

// UnmarshalJSON skips invalid entries so one bad value cannot hide the rest.
func (t *texts) UnmarshalJSON(data []byte) error {
	*t = texts{}
	var each []json.RawMessage
	t.odd = json.Unmarshal(data, &each) != nil
	if each == nil { // no list, or null
		return nil
	}
	t.all = []string{}
	for _, raw := range each {
		var s string
		if json.Unmarshal(raw, &s) != nil || s == "" { // null is "" too
			t.odd = true
			continue
		}
		t.all = append(t.all, s)
	}
	if t.odd && len(t.all) == 0 {
		t.all, t.blank = nil, true
	}
	return nil
}

// reasoning holds the effort levels that OpenRouter reports.
type reasoning struct{ efforts texts }

// UnmarshalJSON flags malformed reasoning without rejecting the model.
func (r *reasoning) UnmarshalJSON(data []byte) error {
	var said struct {
		Efforts texts `json:"supported_efforts"`
	}
	odd := json.Unmarshal(data, &said) != nil
	r.efforts = said.Efforts
	r.efforts.odd = r.efforts.odd || odd
	return nil
}
