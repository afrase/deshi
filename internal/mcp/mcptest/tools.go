package mcptest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Pixel is a whole picture, as the tool pictures gives it.
var Pixel, _ = base64.StdEncoding.DecodeString(
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

// call does one of Tools. Before anything else it writes "call" and the tool's
// name to the journal. What echo is to say comes after that, so that a test can
// tell its calls apart.
func (c *core) call(ctx context.Context, m message, back line) {
	var params struct {
		Name      string
		Arguments struct {
			Text, Name string
			Signs      int
			Quiet      bool
		}
		Meta struct {
			Token any `json:"progressToken"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(m.Params, &params); err != nil {
		back.send(refusal(m.ID, -32602, err.Error(), nil))
		return
	}
	if params.Name == "hang" { // before the journal has it: a test goes on from there
		c.hang.Do(func() { close(c.silent) })
	}
	c.write("call " + params.Name)
	c.mu.Lock()
	c.calls++
	calls := c.calls
	c.mu.Unlock()
	args := params.Arguments
	switch params.Name {
	case "echo":
		c.write("echo " + args.Text)
		back.send(answer(m.ID, textResult(args.Text)))
	case "count":
		back.send(answer(m.ID, textResult(strconv.Itoa(calls))))
	case "env":
		back.send(answer(m.ID, textResult(os.Getenv(args.Name))))
	case "fail":
		result := textResult("the oven is cold")
		result["isError"] = true
		back.send(answer(m.ID, result))
	case "refuse":
		back.send(refusal(m.ID, -32602, "loaves has to be a number", nil))
	case "wait", "slow":
		for i := range args.Signs {
			back.send(object{"jsonrpc": "2.0", "method": "notifications/progress", "params": object{
				"progressToken": params.Meta.Token, "progress": i + 1,
			}})
		}
		if params.Name == "slow" {
			back.send(answer(m.ID, textResult("done at last")))
			return
		}
		<-ctx.Done()
		c.write("cancelled wait")
	case "hang":
		<-ctx.Done()
	case "die":
		back.die()
	case "rubbish":
		back.raw("Now baking...\n{\"loaves\": 3}\n[1, 2]\n{\"jsonrpc\": \"2.0\", \"id\": {}, \"result\": 7}\nnull\n\n{\"jsonrpc\"\n")
		back.send(answer(m.ID, textResult("clean")))
	case "flood":
		piece := strings.Repeat("flour ", 10_000)
		back.raw(`{"jsonrpc": "2.0", "id": ` + string(m.ID) + `, "result": "`)
		for ctx.Err() == nil {
			back.raw(piece)
		}
	case "child":
		back.send(answer(m.ID, startChild()))
	case "grow":
		c.mu.Lock()
		c.grown++
		c.mu.Unlock()
		if !args.Quiet {
			c.changed()
		}
		back.send(answer(m.ID, textResult("grown")))
	case "pictures":
		back.send(answer(m.ID, pictures()))
	case "data":
		back.send(answer(m.ID, object{
			"resultType": "complete", "content": []object{}, "structuredContent": object{"loaves": json.Number("9007199254740993"), "kind": "<rye>"},
		}))
	case "ask":
		back.send(answer(m.ID, object{
			"resultType": "input_required", "content": []object{}, "requestState": "half baked", "inputRequests": object{},
		}))
	default:
		back.send(refusal(m.ID, -32602, "unknown tool: "+params.Name, nil))
	}
}

// startChild leaves a program running that holds nothing of the server's.
func startChild() object {
	cmd := exec.Command("sleep", "60") //nolint:noctx // whoever ends the server has to end it
	if err := cmd.Start(); err != nil {
		return textResult(err.Error())
	}
	return textResult(strconv.Itoa(cmd.Process.Pid))
}

func pictures() object {
	data := base64.StdEncoding.EncodeToString
	return object{"resultType": "complete", "content": []object{
		{"type": "text", "text": "a loaf"},
		{"type": "image", "mimeType": "image/png", "data": data(Pixel)},
		{"type": "audio", "mimeType": "audio/wav", "data": data([]byte("crunch"))},
		{"type": "resource_link", "name": "recipe", "uri": "file:///recipe.txt", "description": "how it is made"},
		{"type": "resource", "resource": object{"uri": "note:1", "text": "more salt"}},
		{"type": "resource", "resource": object{"uri": "garden://plan.pdf", "mimeType": "application/pdf", "blob": data([]byte("%PDF"))}},
	}}
}
