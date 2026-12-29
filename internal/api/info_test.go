package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// gateway answers GET for each path with a text, and 404 for any other.
func gateway(asked *[]string, answers map[string]string) *Connection {
	return offline(func(r *http.Request) (*http.Response, error) {
		*asked = append(*asked, r.URL.Path)
		answer, ok := answers[r.URL.Path]
		resp := respond(strings.NewReader(answer))
		if !ok {
			resp.StatusCode = http.StatusNotFound
		}
		return resp, nil
	})
}

func shownModels(models []Model) string {
	var all []string
	for _, m := range models {
		adaptive, _ := json.Marshal(m.Adaptive)
		efforts, _ := json.Marshal(m.Efforts)
		line := fmt.Sprintf("%s %d/%d %s|%s", m.ID, m.Window, m.Output, adaptive, efforts)
		var apis []string
		for _, a := range m.APIs {
			apis = append(apis, string(a))
		}
		if apis != nil {
			line += " " + strings.Join(apis, ",")
		}
		if m.Other {
			line += " other"
		}
		all = append(all, line)
	}
	return strings.Join(all, "\n")
}

func TestComplete(t *testing.T) {
	const deployments, groups = "/v1/model/info", "/model_group/info"
	nested := func(fields string) string { return `{"model_name":"loaf","model_info":{` + fields + `}}` }
	flat := func(fields string) string { return `{"model_group":"loaf","model_name":"A loaf",` + fields + `}` }
	for name, c := range map[string]struct {
		path, entries, want string
	}{
		"nested":                   {deployments, nested(`"max_input_tokens":200000,"max_output_tokens":8000`), "200000/8000 null|null"},
		"flat":                     {groups, flat(`"max_input_tokens":200000.0,"max_output_tokens":8000.0`), "200000/8000 null|null"},
		"flat without a group":     {groups, `{"model_name":"loaf","max_input_tokens":200000}`, "200000/0 null|null"},
		"strings":                  {deployments, nested(`"max_input_tokens":"200000","max_output_tokens":" 8e3 "`), "200000/8000 null|null"},
		"nulls":                    {deployments, nested(`"max_input_tokens":null,"max_output_tokens":null,"supports_reasoning":null`), "0/0 null|null"},
		"no numbers":               {deployments, nested(`"max_input_tokens":"many","max_output_tokens":[1],"supports_reasoning":{"low":1}`), "0/0 null|null"},
		"no sensible ones":         {deployments, nested(`"max_input_tokens":-200000,"max_output_tokens":1e300`), "0/0 null|null"},
		"only the output":          {deployments, nested(`"max_output_tokens":8000`), "0/8000 null|null"},
		"odd entries beside it":    {deployments, `null,7,"loaf",[],{"model_name":7},{"model_name":"loaf","model_info":"big"},` + nested(`"max_input_tokens":200000`), "200000/0 null|null"},
		"of another model":         {deployments, `{"model_name":"oven/*","model_info":{"max_input_tokens":200000,"supports_reasoning":false}}`, "0/0 null|null"},
		"the label of another":     {groups, `{"model_group":"bun","model_name":"loaf","max_input_tokens":200000}`, "0/0 null|null"},
		"several deployments":      {deployments, nested(`"max_input_tokens":200000,"max_output_tokens":4000`) + "," + nested(`"max_input_tokens":100000,"max_output_tokens":8000`) + "," + nested(`"max_input_tokens":null`), "100000/4000 null|null"},
		"tiny":                     {deployments, nested(`"max_input_tokens":100,"max_output_tokens":1`), "0/0 null|null"},
		"one of them tiny":         {deployments, nested(`"max_input_tokens":1`) + "," + nested(`"max_input_tokens":200000`), "200000/0 null|null"},
		"small":                    {deployments, nested(`"max_input_tokens":8192,"max_output_tokens":1024`), "8192/1024 null|null"},
		"a reply fills the window": {deployments, nested(`"max_input_tokens":32768,"max_output_tokens":32768`), "32768/8192 null|null"},
		"a reply fills most of it": {deployments, nested(`"max_input_tokens":65536,"max_output_tokens":60000`), "65536/16384 null|null"},
		"it doesn't reason":        {deployments, nested(`"supports_reasoning":false`), "0/0 false|[]"},
		"it reasons":               {deployments, nested(`"supports_reasoning":true`), "0/0 null|null"},
		"only one of them does":    {deployments, nested(`"supports_reasoning":false`) + "," + nested(`"supports_reasoning":true`), "0/0 null|null"},
		"no in words":              {deployments, nested(`"supports_reasoning":"false"`), "0/0 null|null"},
		"a group doesn't reason":   {groups, flat(`"max_input_tokens":200000,"supports_reasoning":false`), "200000/0 false|[]"},
		"efforts":                  {groups, flat(`"supported_reasoning_efforts":["low","max"],"supports_reasoning":true`), `0/0 null|["low","max"]`},
		"no efforts":               {groups, flat(`"max_input_tokens":200000,"supported_reasoning_efforts":[]`), "200000/0 null|[]"},
		"efforts of two":           {deployments, nested(`"supported_reasoning_efforts":["low","max"]`) + "," + nested(`"supported_reasoning_efforts":["low"]`), `0/0 null|["low"]`},
		"efforts unknown":          {groups, flat(`"max_input_tokens":200000,"supported_reasoning_efforts":null`), "200000/0 null|null"},
		"where it is asked":        {groups, flat(`"supported_endpoints":["/v1/chat/completions","/v1/responses"]`), "0/0 null|null responses,chat"},
		"it makes pictures":        {groups, flat(`"mode":"image_generation"`), "0/0 null|null other"},
		"a group nobody knows":     {groups, flat(`"max_input_tokens":null,"supports_reasoning":false`), "0/0 null|null"},
	} {
		models := []Model{{ID: "loaf"}}
		var asked []string
		gateway(&asked, map[string]string{c.path: `{"data":[` + c.entries + `]}`}).complete(t.Context(), true, models)
		if got := shownModels(models); got != "loaf "+c.want {
			t.Errorf("%s: got %s", name, got)
		}
	}
}

// Prices are for one token there and for a million here.
func TestThePricesOfAGateway(t *testing.T) {
	nested := func(fields string) string { return `{"model_name":"loaf","model_info":{` + fields + `}}` }
	const all = `"input_cost_per_token":4e-06,"output_cost_per_token":0.00002,"cache_read_input_token_cost":"2e-7","cache_creation_input_token_cost":0.000005`
	for name, c := range map[string]struct{ path, entries, want string }{
		"all of them":      {"/v1/model/info", nested(all), `{"input":4,"cache_read":0.2,"cache_write":5,"output":20}`},
		"a group":          {"/model_group/info", `{"model_group":"loaf",` + all + `}`, `{"input":4,"cache_read":0.2,"cache_write":5,"output":20}`},
		"an hour's too":    {"/v1/model/info", nested(all + `,"cache_creation_input_token_cost_above_1hr":0.000008`), `{"input":4,"cache_read":0.2,"cache_write":5,"cache_write_1h":8,"output":20}`},
		"two that agree":   {"/v1/model/info", nested(all) + "," + nested(all), `{"input":4,"cache_read":0.2,"cache_write":5,"output":20}`},
		"two that don't":   {"/v1/model/info", nested(all) + "," + nested(`"input_cost_per_token":1e-6`) + "," + nested(all), "null"},
		"one says nothing": {"/v1/model/info", nested(`"mode":"chat"`) + "," + nested(`"input_cost_per_token":1e-6`), `{"input":1}`},
		"zeros":            {"/v1/model/info", nested(`"input_cost_per_token":0,"output_cost_per_token":0.0`), "null"},
		"free to ask":      {"/v1/model/info", nested(`"input_cost_per_token":0,"output_cost_per_token":1e-6`), `{"input":0,"output":1}`},
		"odd ones":         {"/v1/model/info", nested(`"input_cost_per_token":-1,"output_cost_per_token":[1],"cache_read_input_token_cost":null`), "null"},
	} {
		models := []Model{{ID: "loaf"}}
		var asked []string
		gateway(&asked, map[string]string{c.path: `{"data":[` + c.entries + `]}`}).complete(t.Context(), true, models)
		if got, _ := json.Marshal(models[0].Prices); string(got) != c.want {
			t.Errorf("%s: got %s", name, got)
		}
	}
}

// The second place has one price for all deployments, also when the first says that
// they differ.
func TestDeploymentsThatDifferHaveNoPrice(t *testing.T) {
	models := []Model{{ID: "loaf"}}
	var asked []string
	gateway(&asked, map[string]string{
		"/v1/model/info": `{"data":[{"model_name":"loaf","model_info":{"input_cost_per_token":1e-6}},
			{"model_name":"loaf","model_info":{"input_cost_per_token":9e-6}}]}`,
		"/model_group/info": `{"data":[{"model_group":"loaf","max_input_tokens":100000,"input_cost_per_token":9e-6}]}`,
	}).complete(t.Context(), true, models)
	if len(asked) != 2 || models[0].Prices != nil || models[0].Window != 100_000 {
		t.Errorf("asked %q, got %+v", asked, models[0])
	}
}

// If the list has both limits they stand, and an address is only asked for what is
// still missing. Whichever of the three a limit comes
// from, a reply leaves room for the chat.
func TestCompleteOnlyAdds(t *testing.T) {
	answers := map[string]string{
		"/v1/model/info": `{"data":[
			{"model_name":"loaf","model_info":{"max_input_tokens":100000,"max_output_tokens":4000,"supports_reasoning":false}},
			{"model_name":"bun","model_info":{"max_input_tokens":100000,"supports_reasoning":null}},
			{"model_name":"oat","model_info":{"max_output_tokens":65536}}]}`,
		"/model_group/info": `{"data":[
			{"model_group":"bun","max_input_tokens":300000,"max_output_tokens":9000,"supports_reasoning":false},
			{"model_group":"rye","max_input_tokens":300000},
			{"model_group":"oat","max_input_tokens":65536,"max_output_tokens":60000}]}`,
	}
	said := Model{ID: "loaf", Window: 200_000, Output: 8000, Adaptive: new(true), Efforts: []string{"low"}}
	for _, c := range []struct {
		models      []Model
		want, asked string
	}{
		{nil, "", ""},
		{[]Model{said}, "loaf 200000/8000 true|[\"low\"]", ""},
		{[]Model{said, {ID: "bun"}}, "loaf 200000/8000 true|[\"low\"]\nbun 100000/0 null|null", "/v1/model/info /model_group/info"},
		{
			[]Model{{ID: "loaf", Window: 200_000}, {ID: "bun"}, {ID: "rye"}},
			"loaf 200000/4000 false|[]\nbun 100000/0 null|null\nrye 300000/0 null|null", "/v1/model/info /model_group/info",
		},
		{
			[]Model{{ID: "loaf", Window: 100_000, Output: 90_000}, {ID: "oat"}, {ID: "rye", Output: 90_000}},
			"loaf 100000/90000 false|[]\noat 65536/16384 null|null\nrye 300000/75000 null|null", "/v1/model/info /model_group/info",
		},
	} {
		var asked []string
		gateway(&asked, answers).complete(t.Context(), true, c.models)
		if got := shownModels(c.models); got != c.want {
			t.Errorf("got\n%s\nwant\n%s", got, c.want)
		}
		if got := strings.Join(asked, " "); got != c.asked {
			t.Errorf("asked for %q, want %q", got, c.asked)
		}
	}
}

// A server that doesn't know the addresses, or answers with something else,
// changes nothing.
func TestCompleteOfNothing(t *testing.T) {
	for _, answer := range []string{"", "[]", `{"data":null}`, `{"data":{"model_name":"loaf"}}`, `{"data":[`, "<title>Sign in</title>", `{"data":[]}`} {
		models := []Model{{ID: "loaf", Output: 8000}}
		var asked []string
		gateway(&asked, map[string]string{"/v1/model/info": answer, "/model_group/info": answer}).complete(t.Context(), true, models)
		if got := shownModels(models); got != "loaf 0/8000 null|null" || len(asked) != 2 {
			t.Errorf("%s: got %s after %q", answer, got, asked)
		}
	}
}

// Nobody waits long for it, whether the server is silent or slow.
func TestCompleteEndsSoon(t *testing.T) {
	for name, body := range map[string]func(*http.Request) io.Reader{
		"silent": nil,
		"slow": func(r *http.Request) io.Reader {
			return &slow{pause: time.Second, pieces: strings.Split(strings.Repeat(" ", 1000), ""), stop: r.Context().Done()}
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			c := offline(func(r *http.Request) (*http.Response, error) {
				if body == nil {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return respond(body(r)), nil
			})
			began, models := time.Now(), []Model{{ID: "loaf"}}
			c.complete(t.Context(), true, models)
			if took := time.Since(began); took != infoWait || shownModels(models) != "loaf 0/0 null|null" {
				t.Errorf("%s: %s after %s", name, shownModels(models), took)
			}
		})
	}
}
