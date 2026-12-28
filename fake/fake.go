// Package fake is a model server for tests. It plays a script and checks
// each request as strictly as a real server would, or more. It speaks
// Anthropic Messages, OpenAI Responses and Chat Completions, each at its own path,
// and a script says nothing of which.
//
//	s := fake.New(
//		fake.Reply{fake.Thinking("Look first."), fake.Command{Command: "make test"}},
//		fake.HTTPError{Status: 529, Body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`},
//		fake.Reply{fake.Text("All tests pass.")},
//	)
//	web := httptest.NewServer(s)
package fake

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// Step answers one request: a Reply or an HTTPError.
type Step interface{ step() }

// Reply streams its parts in order. Without a Stop among them it ends the
// way a real one would: with tool_use if it has a command, else as done.
type Reply []Part

// HTTPError answers without a stream.
type HTTPError struct {
	Status int
	Header http.Header
	Body   string
}

func (Reply) step()     {}
func (HTTPError) step() {}

// Part is a piece of a Reply: Thinking, Redacted, Text, Command, Arguments,
// Call, Stop, Break, StreamError or Silence.
type Part interface{ part() }

// Thinking is a block of thinking. The server signs it for the request it
// answers and, like a real one, shows its text only if that was asked for.
type Thinking string

// Redacted is a block of thinking that is hidden from the client. It comes
// whole and has to go back like any other.
type Redacted struct{}

// Text is a block of text.
type Text string

// Command calls the request's first tool.
type Command struct {
	Command string
	Wait    int // seconds; 0: left out
}

// Arguments calls the request's first tool with this text as its arguments,
// to send what is cut or no JSON at all.
type Arguments string

// Call calls the tool of that name, which the request need not have.
type Call struct{ Tool, Arguments string }

// Stop is the reason the reply gives for its end, in no API's own words.
type Stop string

// The reasons for a Stop.
const (
	End     Stop = "end"
	ToolUse Stop = "tool_use"
	Length  Stop = "length"
	Window  Stop = "window"
	Refusal Stop = "refusal"
)

// Break drops the connection inside the block before it.
type Break struct{}

// StreamError sends an error inside the block before it and ends the
// stream.
type StreamError struct{ Type, Message string }

// Silence sends nothing until the test closes the channel or the client
// goes away. The block before it is still open meanwhile.
type Silence <-chan struct{}

func (Thinking) part()    {}
func (Redacted) part()    {}
func (Text) part()        {}
func (Command) part()     {}
func (Arguments) part()   {}
func (Call) part()        {}
func (Stop) part()        {}
func (Break) part()       {}
func (StreamError) part() {}
func (Silence) part()     {}

// Limits are what the server takes in one request. 0 is no limit. A
// request over one is refused and takes no step of the script.
type Limits struct {
	Bytes  int
	Tokens int // 4 bytes of the request to a token, without its images' data
	Images int
	Code   string // that the refusal has, as "context_length_exceeded"; "" for none, as from a real server
}

// Model is an entry of the server's model list.
type Model struct {
	ID, Name       string
	Window, Output int64 // 0: not said
	Adaptive       bool
	Efforts        []string
	// APIs are the ends of the paths that take the model, as "messages" or "chat/completions". Another
	// answers as Elsewhere says. nil is all of them, and then the list says
	// nothing of it.
	APIs []string
	// Serves is the model that a reply says it is from, as if this one were an alias.
	// "" is this one.
	Serves string
	// Costs are in what InfoDeployments and InfoGroups say of it, in USD for a token and
	// by the names there, as "input_cost_per_token".
	Costs map[string]float64
	// Elsewhere answers over an API that doesn't take the model. It is no step
	// of the script. nil is a 404 that says there is no such model.
	Elsewhere Step
	// Lacks has the names of fields that the server doesn't know for this model,
	// as "cache_control" or "reasoning.summary". A request with one is refused,
	// which is no violation. Refuses may say how.
	Lacks []string
	// Silent leaves all but the id and the name out of the list. The model
	// still takes only what the fields above say, but to send it more is no
	// violation then: nobody could know.
	Silent bool
	// Refuses answers a request to a silent model that has a field it doesn't
	// take. It is no step of the script. nil is a real server's refusal, which
	// names the first such field.
	Refuses Step
}

// Info is a form in which the server says more of its models than their list
// does, a silent model's limits too. Both are those of LiteLLM's proxy.
type Info string

// The two forms, each at an address of its own.
const (
	InfoGroups      Info = "/model_group/info" // an entry has all of a model beside its id
	InfoDeployments Info = "/v1/model/info"    // an entry has it in an object of its own
)

// Request is what the server got.
type Request struct {
	Path   string
	Header http.Header
	Body   []byte
}

// Server is an http.Handler that plays a script. Its methods may be called
// at any time.
type Server struct {
	mu         sync.Mutex
	steps      []Step
	models     []Model
	limits     Limits
	session    string
	keyHeader  string
	root       string
	apis       []string
	info       []Info
	requests   []Request
	violations []string
	calls      int
}

// New makes a server that answers one request with each step.
func New(steps ...Step) *Server { return &Server{steps: steps, root: "/v1"} }

// Add puts steps at the end of the script.
func (s *Server) Add(steps ...Step) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append(s.steps, steps...)
}

// SetModels sets the model list. Without one the server has none and
// answers 404.
func (s *Server) SetModels(models ...Model) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = models
}

// SetLimits sets the size of request the server takes from now on.
func (s *Server) SetLimits(l Limits) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = l
}

// SetInfo sets the forms in which the server says more of its models. It answers
// 404 where the others would be, which is no violation.
func (s *Server) SetInfo(forms ...Info) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info = forms
}

// SetSessionHeader names the header that has to say which chat a request for a
// reply is of. A request for the model list is of none, so it is wrong there.
// Without a name the server doesn't look.
func (s *Server) SetSessionHeader(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = name
}

// at says whether a path ends as an API's does, behind that root. Anything may
// stand in front.
func at(path, root, end string) bool {
	rest, ok := strings.CutSuffix(path, root+end)
	return ok && (root != "" || !strings.HasSuffix(rest, "/v1"))
}

// SetKeyHeader names the only header in which the server takes a key. A request
// that has it in another one is refused, which is no violation: nobody can know.
func (s *Server) SetKeyHeader(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keyHeader = name
}

// SetRoot sets what stands in front of the paths of the APIs, "/v1" at first.
// Where they would be with another root the server answers 404, which is no
// violation either.
func (s *Server) SetRoot(root string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.root = root
}

// SetAPIs names the only APIs that the server has, by the ends of their paths.
// Where another would be it answers 404, which is no violation.
func (s *Server) SetAPIs(names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apis = names
}

// Requests gives all requests so far, those that were refused too.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Violations says what was wrong with the requests so far. A request that
// breaks a rule gets the answer of a real server and takes no step of the
// script. A test checks at its end that there were none.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.violations)
}

// Changed gives the requests for a reply, counted from 1, that don't go on
// from the bytes of the one before: something in front of the last message, or
// in it, is another. A real server has to read all from there on anew. It may
// be right, so it is no violation.
func (s *Server) Changed() []int {
	var changed []int
	var before []byte
	n := 0
	for _, r := range s.Requests() {
		api := wireOf(r.Path)
		if api == nil {
			continue
		}
		n++
		if !bytes.HasPrefix(r.Body, before) {
			changed = append(changed, n)
		}
		var ok bool
		if before, ok = bytes.CutSuffix(r.Body, []byte("]}]}")); !ok { // more may come in the last message
			before = bytes.TrimSuffix(r.Body, []byte("]}"))
			if api.name == "chat/completions" { // its content may be one text
				before = bytes.TrimSuffix(before, []byte(`"}`))
			}
		}
	}
	return changed
}

// ServeHTTP answers a request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return // the client went away
	}
	s.mu.Lock()
	s.requests = append(s.requests, Request{r.URL.Path, r.Header.Clone(), body})
	number, session, keyHeader, root, apis := len(s.requests), s.session, s.keyHeader, s.root, s.apis
	s.mu.Unlock()
	w.Header().Set("Request-Id", fmt.Sprintf("req_%d", number))
	if err := checkSession(r, session); err != nil {
		s.violation(number, err.Error())
		writeProblem(w, err)
		return
	}

	if err := checkKey(r.Header, keyHeader); err != nil {
		if keyHeader == "" {
			s.violation(number, err.Error())
		}
		writeProblem(w, err)
		return
	}

	api := wireOf(r.URL.Path)
	switch {
	case r.Method == http.MethodGet && at(r.URL.Path, root, "/models") && r.Header.Get("Anthropic-Version") == "":
		s.listModels(w)
	case r.Method == http.MethodGet && at(r.URL.Path, root, "/models"):
		s.listMessagesModels(w, r)
	case r.Method == http.MethodPost && api != nil && at(r.URL.Path, root, "/"+api.name) && (apis == nil || slices.Contains(apis, api.name)):
		s.converse(w, r, number, body, api)
	case api != nil || strings.HasSuffix(r.URL.Path, "/models"): // with another root, or for another server
		http.NotFound(w, r)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, string(InfoGroups)):
		s.modelInfo(w, r, InfoGroups)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, string(InfoDeployments)):
		s.modelInfo(w, r, InfoDeployments)
	default:
		s.violation(number, r.Method+" "+r.URL.Path+": no such address")
		http.NotFound(w, r)
	}
}

func (s *Server) violation(request int, what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.violations = append(s.violations, fmt.Sprintf("request %d: %s", request, what))
}

// next takes the next step of the script.
func (s *Server) next() (Step, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steps) == 0 {
		return nil, false
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	return step, true
}

// callID gives each call an id of its own.
func (s *Server) callID(kind string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return fmt.Sprintf("%s_%02d", kind, s.calls)
}
