package fake

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// responsesBody has the fields that may be sent. The last one is of gateways that
// hand the request on to another API.
type responsesBody struct {
	Model     string `json:"model"`
	Stream    bool   `json:"stream"`
	Store     *bool  `json:"store"`
	MaxOutput int64  `json:"max_output_tokens"`
	Reasoning struct {
		Effort  string `json:"effort"`
		Summary string `json:"summary"`
	} `json:"reasoning"`
	Include      []string          `json:"include"`
	CacheKey     string            `json:"prompt_cache_key"`
	Metadata     json.RawMessage   `json:"metadata"`
	Tools        json.RawMessage   `json:"tools"`
	ToolChoice   string            `json:"tool_choice"`
	Input        []json.RawMessage `json:"input"`
	CacheControl json.RawMessage   `json:"cache_control"`
}

// responsesItem has the fields of all kinds of item.
type responsesItem struct {
	Type      string            `json:"type"`
	ID        string            `json:"id"`
	Status    string            `json:"status"`
	Role      string            `json:"role"`
	Phase     string            `json:"phase"`
	Content   []json.RawMessage `json:"content"`
	Summary   []json.RawMessage `json:"summary"`
	Encrypted string            `json:"encrypted_content"`
	CallID    string            `json:"call_id"`
	Name      string            `json:"name"`
	Arguments *string           `json:"arguments"`
	Output    json.RawMessage   `json:"output"`
}

type responsesPart struct {
	Type        string          `json:"type"`
	Text        string          `json:"text"`
	Refusal     string          `json:"refusal"`
	Annotations json.RawMessage `json:"annotations"`
	Logprobs    json.RawMessage `json:"logprobs"`
	ImageURL    string          `json:"image_url"`
}

// coded is a refusal as OpenAI's APIs have it, with a code and the field.
func coded(code, param, format string, args ...any) error {
	return &problem{
		status: http.StatusBadRequest, kind: "invalid_request_error", code: code, param: param,
		message: fmt.Sprintf(format, args...),
	}
}

func unknownParameter(field string) error {
	return coded("unknown_parameter", field, "Unknown parameter: '%s'.", field)
}

// responsesEfforts are the levels of the API. Each model takes some of them.
var responsesEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

func quotedList(words []string) string {
	all := make([]string, len(words))
	for i, w := range words {
		all[i] = "'" + w + "'"
	}
	last := len(all) - 1
	if last < 1 {
		return strings.Join(all, "")
	}
	return strings.Join(all[:last], ", ") + ", and " + all[last]
}

func (m Model) takesEffort(effort string) error {
	const field = "reasoning.effort"
	switch {
	case effort == "" || slices.Contains(m.Efforts, effort):
		return nil
	case len(m.Efforts) == 0:
		return coded("unsupported_parameter", field, "Unsupported parameter: '%s' is not supported with this model.", field)
	case !slices.Contains(responsesEfforts, effort):
		return coded("invalid_value", field, "Invalid value: '%s'. Supported values are: %s.", effort, quotedList(responsesEfforts))
	default:
		return coded("unsupported_value", field, "Unsupported value: '%s' is not supported with the '%s' model. Supported values are: %s.",
			effort, m.ID, quotedList(m.Efforts))
	}
}

func checkResponses(_ http.Header, body []byte, models []Model) (*conversation, error) {
	var b responsesBody
	if err := strict(body, &b); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return nil, unknownParameter(strings.Trim(field, `"`))
		}
		return nil, coded("invalid_type", "", "%v", err)
	}
	switch {
	case b.Model == "":
		return nil, coded("missing_required_parameter", "model", "Missing required parameter: 'model'.")
	case !b.Stream:
		return nil, coded("", "stream", "this server only streams")
	case b.Store == nil || *b.Store:
		return nil, coded("", "store", "this server keeps nothing, so 'store' has to be false")
	case b.ToolChoice != "" && b.ToolChoice != "auto" && b.ToolChoice != "none":
		return nil, coded("invalid_value", "tool_choice", "Invalid value: '%s'.", b.ToolChoice)
	case b.Reasoning.Summary != "" && b.Reasoning.Summary != "auto":
		return nil, coded("invalid_value", "reasoning.summary", "Invalid value: '%s'.", b.Reasoning.Summary)
	case len(b.Input) == 0:
		return nil, coded("missing_required_parameter", "input", "Missing required parameter: 'input'.")
	}
	if err := checkTyped("cache_control", b.CacheControl, "ephemeral"); err != nil {
		return nil, err
	}
	tool, err := checkFunctions(b.Tools)
	if err != nil {
		return nil, err
	}
	c := &conversation{
		// The reasoning of one model is of no use to another.
		prefix: newPrefix(mustJSON(b.Model), b.Tools), model: b.Model, tool: tool, calls: map[string]bool{},
		showsThinking: b.Reasoning.Summary != "", wantsReasoning: slices.Contains(b.Include, "reasoning.encrypted_content"),
	}
	if m := modelIn(body, models); m.ID != "" {
		if c.refusal, c.refuses = m.takesEffort(b.Reasoning.Effort), m.Refuses; c.refusal != nil && !m.Silent {
			return nil, c.refusal
		}
		if m.Output > 0 && b.MaxOutput > m.Output {
			return nil, coded("integer_above_max_value", "max_output_tokens", "Invalid 'max_output_tokens': expected a value <= %d.", m.Output)
		}
	}
	last := ""
	for i, raw := range b.Input {
		if last, err = c.item(i, raw); err != nil {
			return nil, err
		}
	}
	if last != "user" {
		return nil, invalid("input: the last item is of the role %q, so there is nothing to answer", last)
	}
	if err := c.whole(); err != nil {
		return nil, err
	}
	return c, nil
}

// whole checks that no item lacks another.
func (c *conversation) whole() error {
	if c.needs != "" {
		return invalid("Item '%s' of type 'reasoning' was provided without its required following item.", c.needs)
	}
	for id, waits := range c.calls {
		if waits {
			return coded("", "input", "No tool output found for function call %s.", id)
		}
	}
	return nil
}

// item checks one item and gives the role that it is of.
func (c *conversation) item(i int, raw json.RawMessage) (role string, err error) {
	at := fmt.Sprintf("input[%d]", i)
	var it responsesItem
	if err := strict(raw, &it); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return "", unknownParameter(at + "." + strings.Trim(field, `"`))
		}
		return "", coded("invalid_type", at, "%s: %v", at, err)
	}
	if it.Type == "reasoning" {
		return "assistant", c.reasoning(at, it)
	}
	switch _, with, ok := strings.Cut(it.ID, "_with_"); {
	case ok && c.needs != with:
		return "", invalid("Item '%s' of type '%s' was provided without its required 'reasoning' item: '%s'.", it.ID, it.Type, with)
	case !ok && c.needs != "":
		return "", c.whole()
	}
	c.needs = ""
	switch it.Type {
	case "message":
		role, err = it.Role, c.responsesMessage(at, i, it)
	case "function_call":
		role, err = "assistant", c.functionCall(at, it)
	case "function_call_output":
		role, err = "user", c.functionOutput(at, it)
	default:
		err = coded("invalid_value", at+".type", "Invalid value: '%s'.", it.Type)
	}
	c.prefix.add(role, raw)
	return role, err
}

func (c *conversation) reasoning(at string, it responsesItem) error {
	switch {
	case it.ID == "" || it.Summary == nil:
		return coded("missing_required_parameter", at, "%s: an item of reasoning needs its id and its summary", at)
	case it.Encrypted == "":
		return &problem{
			status: http.StatusNotFound, kind: "invalid_request_error", param: "input",
			message: fmt.Sprintf("Item with id '%s' not found. Items are not persisted when `store` is set to false. "+
				"Try again with `store` set to true, or remove this item from your input.", it.ID),
		}
	}
	if c.prefix.verify("", it.Encrypted) != "" {
		return coded("invalid_encrypted_content", at+".encrypted_content",
			"The encrypted content for item %s could not be verified. Reason: Encrypted content could not be decrypted or parsed.", it.ID)
	}
	c.needs = it.ID
	return nil
}

func (c *conversation) responsesMessage(at string, i int, it responsesItem) error {
	allowed := map[string][]string{
		"developer": {"input_text"}, "user": {"input_text", "input_image"}, "assistant": {"output_text", "refusal"},
	}[it.Role]
	switch {
	case allowed == nil || it.Role == "developer" && i > 0:
		return coded("invalid_value", at+".role", "%s: a message of the role '%s' can't be here", at, it.Role)
	case len(it.Content) == 0:
		return coded("missing_required_parameter", at+".content", "%s: a message needs content", at)
	case it.Role == "user":
		if err := c.whole(); err != nil {
			return err
		}
	}
	return c.parts(at+".content", it.Content, allowed)
}

func (c *conversation) parts(at string, raws []json.RawMessage, allowed []string) error {
	for j, raw := range raws {
		at := fmt.Sprintf("%s[%d]", at, j)
		var p responsesPart
		if err := strict(raw, &p); err != nil {
			return coded("invalid_type", at, "%s: %v", at, err)
		}
		switch {
		case !slices.Contains(allowed, p.Type):
			return coded("invalid_value", at, "Invalid value: '%s'. Supported values are: %s.", p.Type, quotedList(allowed))
		case p.Type == "input_image":
			if err := c.responsesImage(at, p.ImageURL); err != nil {
				return err
			}
		case strings.TrimSpace(p.Text+p.Refusal) == "":
			return invalid("%s: this server takes no empty text", at) // some do
		}
	}
	return nil
}

func (c *conversation) responsesImage(at, address string) error {
	var b messagesBlock
	head, data, _ := strings.Cut(address, ";base64,")
	b.Source.Type, b.Source.Data = "base64", data
	b.Source.MediaType, _ = strings.CutPrefix(head, "data:")
	if err := c.image(at, b); err != nil {
		return coded("invalid_image_url", at+".image_url", "Invalid '%s.image_url'. Expected a base64-encoded data URL with an image MIME type.", at)
	}
	return nil
}

func (c *conversation) functionCall(at string, it responsesItem) error {
	var input map[string]any
	switch _, known := c.calls[it.CallID]; {
	case !callID.MatchString(it.CallID) || !callID.MatchString(it.Name):
		return coded("string_above_max_length", at, "%s: a call needs an id and a name of up to 64 letters, digits, dashes and underscores", at)
	case known:
		return invalid("%s: the call id %s is there twice", at, it.CallID)
	case it.Arguments == nil || json.Unmarshal([]byte(*it.Arguments), &input) != nil || input == nil:
		return coded("invalid_type", at+".arguments", "%s: the arguments have to be a JSON object", at)
	}
	c.calls[it.CallID] = true
	return nil
}

func (c *conversation) functionOutput(at string, it responsesItem) error {
	if !c.calls[it.CallID] {
		return coded("", "input", "No tool call found for function call output with call_id %s.", it.CallID)
	}
	c.calls[it.CallID] = false
	var text string
	if json.Unmarshal(it.Output, &text) == nil {
		return nil
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(it.Output, &parts); err != nil || len(parts) == 0 {
		return coded("invalid_type", at+".output", "%s: the output has to be a text or a list", at)
	}
	return c.parts(at+".output", parts, []string{"input_text", "input_image"})
}

// checkFunctions gives the name of the first tool, "" if there is none.
func checkFunctions(raw json.RawMessage) (string, error) {
	var tools []struct {
		Type        string `json:"type"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Parameters  struct {
			Type       string          `json:"type"`
			Properties json.RawMessage `json:"properties"`
			Required   []string        `json:"required"`
			Additional *bool           `json:"additionalProperties"`
		} `json:"parameters"`
		Strict *bool `json:"strict"`
	}
	if len(raw) == 0 {
		return "", nil
	}
	if err := strict(raw, &tools); err != nil {
		return "", coded("invalid_type", "tools", "tools: %v", err)
	}
	names := map[string]bool{}
	for i, t := range tools {
		at := fmt.Sprintf("tools[%d]", i)
		switch {
		case t.Type != "function" || !callID.MatchString(t.Name) || t.Parameters.Type != "object":
			return "", coded("invalid_function_parameters", at, "%s: it needs a name and parameters of the type object", at)
		case t.Strict == nil || *t.Strict:
			return "", coded("invalid_function_schema", at+".parameters", "%s: a strict schema has to require every property", at)
		case names[t.Name]:
			return "", errors.New("the names of tools must be unique")
		}
		names[t.Name] = true
	}
	if len(tools) == 0 {
		return "", nil
	}
	return tools[0].Name, nil
}
