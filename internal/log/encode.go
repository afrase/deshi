package log

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// head is what every line begins with. The body's own fields follow.
type head struct {
	N    int64     `json:"n"`
	Time time.Time `json:"t"`
	Kind string    `json:"k"`
}

var bodies = map[string]func([]byte) (Body, error){
	Session{}.kind(): decodeBody[Session],
	Options{}.kind(): decodeBody[Options],
	Turn{}.kind():    decodeBody[Turn],
	Input{}.kind():   decodeBody[Input],
	Request{}.kind(): decodeBody[Request],
	Void{}.kind():    decodeBody[Void],
	Reply{}.kind():   decodeBody[Reply],
	Command{}.kind(): decodeBody[Command],
	Result{}.kind():  decodeBody[Result],
	Ended{}.kind():   decodeBody[Ended],
	Shrink{}.kind():  decodeBody[Shrink],
	Compact{}.kind(): decodeBody[Compact],
	Rewind{}.kind():  decodeBody[Rewind],
	End{}.kind():     decodeBody[End],
}

// decodeBody gives the fields that fit also beside an error about one that
// doesn't.
func decodeBody[T Body](line []byte) (Body, error) {
	var b T
	err := json.Unmarshal(line, &b)
	return b, err
}

// encode writes a record as one line, its fields in the order of the
// types. Raw JSON keeps its bytes but for the space between its tokens;
// newer versions of Go also write U+2028 and U+2029 as escapes. Doing it
// again changes nothing, so what was read back once stays as it is.
func encode(r Record) ([]byte, error) {
	line, err := marshal(head{r.N, r.Time, r.Body.kind()})
	if err != nil {
		return nil, err
	}
	body, err := marshal(r.Body)
	if err != nil {
		return nil, err
	}
	line[len(line)-1] = ',' // one object: {head} and {body} become {head,body}
	line = append(line, body[1:]...)
	return append(line, '\n'), nil
}

// marshal is json.Marshal without the escapes for HTML, which would change
// raw JSON and make text longer.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// decode reads the line that belongs at place n.
func decode(line []byte, n int64) (Record, error) {
	var h head
	if err := json.Unmarshal(line, &h); err != nil {
		return Record{}, err
	}
	if h.N != n {
		return Record{}, fmt.Errorf("it has the number %d", h.N)
	}
	r := Record{N: h.N, Time: h.Time, Body: Unknown{h.Kind}}
	if decode, ok := bodies[h.Kind]; ok {
		body, err := decode(line)
		// The first line of a newer format may have fields of other types.
		// The rest of it still says which chat this is, and its version why
		// it can only be read.
		if s, ok := body.(Session); err != nil && (!ok || s.V <= Version) {
			return Record{}, err
		}
		r.Body = body
	}
	if _, first := r.Body.(Session); first != (n == 1) {
		return Record{}, errors.New("a chat has one session record, the first")
	}
	if b, ok := r.Body.(Rewind); ok && (b.To < 1 || b.To >= n) {
		return Record{}, fmt.Errorf("it goes back to %d, which is not before it", b.To)
	}
	return r, nil
}
