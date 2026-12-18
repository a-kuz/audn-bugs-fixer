package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const toolSchema = `{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"integer"},"options":{"type":"object"}},"required":["command"],"additionalProperties":false}`
const messagesReq = `{"model":"warlock","stream":true,"tools":[{"name":"Bash","input_schema":` + toolSchema + `}]}`
const chatReq = `{"model":"warlock","tools":[{"type":"function","function":{"name":"Bash","parameters":` + toolSchema + `}}]}`
const shellText = "python3 - <<'EOF'\nprint(1 < 2 and 'A & B')\nEOF"
const invoke = `<｜DSML｜ invoke name="Bash">
<｜DSML｜ parameter name="command" string="true">` + shellText + `</｜DSML｜ parameter>
<｜DSML｜ parameter name="timeout" string="false">9007199254740993</｜DSML｜ parameter>
<｜DSML｜ parameter name="options" string="false">{"quiet":true,"ids":[1,2]}</｜DSML｜ parameter>
</｜DSML｜ invoke>`
const example = dsmlStart + "\n" + invoke + "\n" + dsmlEnd

var two = dsmlStart + "\n" + invoke + "\n" + strings.Replace(invoke, shellText, "pwd", 1) + "\n" + dsmlEnd

func TestRecoverCalls(t *testing.T) {
	p := requestTools([]byte(messagesReq), false)
	prefix, c := p.recover("note\n\n" + two + "\n")
	if prefix != "note\n\n" || len(c) != 2 || c[0].id == c[1].id || c[1].input["command"] != "pwd" || c[0].name != "Bash" || c[0].input["command"] != shellText || c[0].input["timeout"] != json.Number("9007199254740993") || obj(c[0].input["options"])["quiet"] != true {
		t.Fatal(prefix, c)
	}
	for _, bad := range []string{
		"inline " + example, "```xml\n" + example, example + "\nexample", example + example, example[:len(example)-1],
		strings.Replace(example, "Bash", "Read", 1), strings.Replace(example, "command", "extra", 1),
		strings.Replace(example, "timeout", "command", 1), strings.Replace(example, "9007199254740993", "true", 1),
		strings.Replace(example, "9007199254740993", "15 x", 1), strings.Replace(example, "<｜DSML｜ invoke", "</｜DSML｜ invoke", 1),
		strings.Replace(two, "pwd", shellText, 1), strings.Replace(two, "Bash", "Hidden", 1), strings.Replace(two, "</｜DSML｜ parameter>", "", 1),
	} {
		if orig, r := p.recover(bad); orig != bad || len(r) > 0 {
			t.Errorf("accepted malformed or ambiguous calls %q", bad)
		}
	}
	for _, req := range []string{
		strings.Replace(messagesReq, "warlock", "other", 1),
		strings.Replace(messagesReq, `"stream":true`, `"tool_choice":{"type":"none"}`, 1),
		strings.Replace(messagesReq, `"stream":true`, `"tool_choice":{"type":"tool","name":"Read"}`, 1),
		strings.Replace(messagesReq, `"stream":true`, `"tool_choice":{"type":"auto","disable_parallel_tool_use":true}`, 1),
		strings.Replace(messagesReq, `"stream":true`, `"messages":[{"role":"user","content":`+string(asJSON(two))+`}]`, 1),
		strings.Replace(messagesReq, `"input_schema"`, `"defer_loading":true,"input_schema"`, 1),
		strings.Replace(messagesReq, toolSchema, `{"$ref":"file:///not-allowed"}`, 1),
	} {
		p := requestTools([]byte(req), false)
		if p != nil {
			if _, r := p.recover(two); len(r) > 0 {
				t.Fatal("bypassed tool restrictions")
			}
		}
	}
}

func anthStart() string {
	return string(wire(object{"type": "message_start", "message": object{"type": "message", "role": "assistant", "content": []object{}, "id": "msg_test", "model": "warlock", "usage": object{"input_tokens": 123, "output_tokens": 0}}}))
}
func anthBlock(i int, field string, fragments ...string) string {
	var b bytes.Buffer
	b.Write(wire(object{"type": "content_block_start", "index": i, "content_block": object{"type": field, field: ""}}))
	for _, f := range fragments {
		b.Write(wire(object{"type": "content_block_delta", "index": i, "delta": object{"type": field + "_delta", field: f}}))
	}
	b.Write(wire(object{"type": "content_block_stop", "index": i}))
	return b.String()
}
func anthEnd(reason string) string {
	return string(wire(object{"type": "message_delta", "delta": object{"stop_reason": reason, "stop_sequence": nil}, "usage": object{"output_tokens": 32}})) + string(wire(object{"type": "message_stop"}))
}
func chatFrame(d object, reason any) string {
	return string(wire(object{"id": "chat_test", "object": "chat.completion.chunk", "model": "warlock", "choices": []object{{"index": 0, "delta": d, "finish_reason": reason}}}))
}

func streamResult(t *testing.T, in string, chat bool) (string, int) {
	t.Helper()
	n := 0
	req := messagesReq
	if chat {
		req = chatReq
	}
	s := eventStream{reader: bufio.NewReaderSize(strings.NewReader(in), 32), policy: requestTools([]byte(req), chat), record: func(i int) { n += i }}
	out, err := io.ReadAll(&s)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), n
}

func TestMessagesStream(t *testing.T) {
	for _, field := range []string{"thinking", "text"} {
		for i := range dsmlStart {
			in := anthStart() + anthBlock(0, field, "a <", " b\n"+two[:i], two[i:]) + anthEnd("end_turn")
			got, n := streamResult(t, in, false)
			if n != 2 || strings.Contains(got, "DSML") || strings.Count(got, `"type":"tool_use"`) != 2 || !strings.Contains(got, `"stop_reason":"tool_use"`) || !strings.Contains(got, `"output_tokens":32`) {
				t.Fatalf("split %d, %d %s", i, n, got)
			}
			var pre string
			var cmds []string
			for _, frame := range strings.Split(got, "\n\n") {
				m := parseObject(eventData([]byte(frame)))
				d := obj(m["delta"])
				pre += str(d[field])
				if d["type"] == "input_json_delta" {
					cmds = append(cmds, str(parseObject([]byte(str(d["partial_json"])))["command"]))
				}
			}
			if pre != "a < b\n" || len(cmds) != 2 || cmds[0] != shellText || cmds[1] != "pwd" {
				t.Fatal(pre, cmds)
			}
		}
	}
}
func TestStreamPassThrough(t *testing.T) {
	block := anthStart() + anthBlock(0, "thinking", "note\n", example)
	sign := string(wire(object{"type": "content_block_delta", "index": 0, "delta": object{"type": "signature_delta", "signature": "signed"}}))
	native := string(wire(object{"type": "content_block_start", "index": 1, "content_block": object{"type": "tool_use", "id": "native", "name": "Bash", "input": object{}}}))
	for _, in := range []string{
		block, block + anthEnd("max_tokens"), block + anthEnd("tool_use"), block + native + anthEnd("end_turn"),
		block + anthBlock(1, "text", "answer") + anthEnd("end_turn"),
		strings.Replace(block, "event: content_block_stop", sign+"event: content_block_stop", 1) + anthEnd("end_turn"),
		block + strings.Split(anthEnd("end_turn"), "event: message_stop")[0],
		block + "event: error\ndata: {\"type\":\"error\"}\n\n",
		block + "data: invalid\n\n",
		anthStart() + anthBlock(0, "text", "a <", "b", "\n<｜DSML｜ calls>") + anthEnd("end_turn"),
		anthStart() + anthBlock(0, "thinking", "<", "div>") + anthEnd("end_turn"),
	} {
		got, n := streamResult(t, in, false)
		if n != 0 || in != got {
			t.Fatal("stream changed", n, got)
		}
	}
}
func TestChatStream(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning", "content"} {
		start := chatFrame(object{"role": "assistant"}, nil) + chatFrame(object{field: "trace\n<｜DS"}, nil) + chatFrame(object{field: two[len("<｜DS"):]}, nil)
		end := chatFrame(object{}, "stop") + "data: {\"choices\":[],\"usage\":{\"total_tokens\":22}}\n\ndata: [DONE]\n\n"
		in := strings.ReplaceAll(start+end, "\n", "\r\n")
		got, n := streamResult(t, in, true)
		if n != 2 || strings.Contains(got, "DSML") || !strings.Contains(got, `"finish_reason":"tool_calls"`) || strings.Count(got, `"name":"Bash"`) != 2 || !strings.Contains(got, `"total_tokens":22`) || !strings.Contains(got, "[DONE]") {
			t.Fatal(n, got)
		}
		for _, bad := range []string{start, start + chatFrame(object{"content": "later"}, nil) + end, start + chatFrame(object{"tool_calls": []object{{"index": 0}}}, nil) + end, start + strings.Replace(end, "stop", "length", 1)} {
			if got, n := streamResult(t, bad, true); n != 0 || got != bad {
				t.Fatal(n, got)
			}
		}
	}
}

func TestNonStreaming(t *testing.T) {
	for _, chat := range []bool{false, true} {
		req := messagesReq
		msg := object{"role": "assistant", "stop_reason": "end_turn", "content": []object{{"type": "thinking", "thinking": "note\n" + two}}}
		if chat {
			req = chatReq
			msg = object{"choices": []object{{"finish_reason": "stop", "message": object{"role": "assistant", "content": nil, "reasoning_content": "note\n" + two}}}}
		}
		p := requestTools([]byte(req), chat)
		got, n := p.repairJSON(asJSON(msg))
		if n != 2 || bytes.Contains(got, []byte("DSML")) || !bytes.Contains(got, []byte("note")) || bytes.Count(got, []byte("9007199254740993")) != 2 {
			t.Fatal(n, string(got))
		}
		if next, n := p.repairJSON(got); n != 0 || !bytes.Equal(next, got) {
			t.Fatal("not idempotent")
		}
		if chat {
			msg["choices"].([]object)[0]["message"].(object)["tool_calls"] = []object{{"id": "native"}}
		} else {
			msg["content"].([]object)[0]["signature"] = "private"
		}
		if got, n := p.repairJSON(asJSON(msg)); n != 0 || !bytes.Equal(got, asJSON(msg)) {
			t.Fatal("native/signed reply changed")
		}
	}
}

func TestLiveDSML(t *testing.T) {
	t.Setenv("AUDN_DSML", "on")
	prefix := anthStart() + strings.Split(anthBlock(0, "thinking", "streaming\n"), "event: content_block_stop")[0]
	rest := strings.SplitN(anthBlock(0, "thinking", two), "\n\n", 2)[1] + anthEnd("end_turn")
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unexpected encoding")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		io.WriteString(w, prefix)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			t.Error("prefix buffered")
		}
		io.WriteString(w, rest)
	}))
	defer upstream.Close()
	dest, _ := url.Parse(upstream.URL)
	server := httptest.NewServer(handler(dest, "all", ""))
	defer server.Close()
	req, _ := http.NewRequest("POST", server.URL+"/v1/messages", strings.NewReader(messagesReq))
	req.Header.Set("X-Api-Key", "dummy")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := make([]byte, len(prefix))
	if _, err = io.ReadFull(res.Body, buf); err != nil || string(buf) != prefix {
		t.Fatal(err, string(buf))
	}
	close(release)
	result, err := io.ReadAll(res.Body)
	if err != nil || !strings.Contains(string(result), `"stop_reason":"tool_use"`) {
		t.Fatal(err, string(result))
	}
	tr, err := http.Get(server.URL + "/trace")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Body.Close()
	b, _ := io.ReadAll(tr.Body)
	if !strings.Contains(string(b), `"dsml":2`) || strings.Contains(string(b), "Bash") {
		t.Fatal(string(b))
	}
}

func TestResponseBoundaries(t *testing.T) {
	p := requestTools([]byte(messagesReq), false)
	for _, m := range []object{
		{"role": "assistant", "stop_reason": "end_turn", "content": []object{{"type": "text", "text": example}, {"type": "tool_use", "id": "a"}}},
		{"role": "assistant", "stop_reason": "max_tokens", "content": []object{{"type": "thinking", "thinking": example}}},
		{"role": "assistant", "stop_reason": "end_turn", "content": []object{{"type": "thinking", "thinking": example}, {"type": "text", "text": "answer"}}},
	} {
		body := asJSON(m)
		if b, n := p.repairJSON(body); n != 0 || !bytes.Equal(b, body) {
			t.Fatal(n, string(b))
		}
	}
	raw := anthStart() + anthBlock(0, "thinking", "note\n", example) + anthBlock(1, "text", "") + anthEnd("end_turn")
	if out, n := streamResult(t, raw, false); n != 1 || !strings.Contains(out, `"index":2`) {
		t.Fatal(n, out)
	}
	if out, n := streamResult(t, raw[len(anthStart()):], false); n != 0 || out != raw[len(anthStart()):] {
		t.Fatal("missing message_start")
	}
	for _, s := range []string{strings.Replace(raw, "end_turn", "stop_sequence", 1), strings.Replace(raw, "thinking_delta", "signature_delta", 1)} {
		if out, n := streamResult(t, s, false); n != 0 || s != out {
			t.Fatal("unsafe conversion")
		}
	}
}

func TestRepairSwitch(t *testing.T) {
	raw := anthStart() + anthBlock(0, "thinking", example) + anthEnd("end_turn")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, raw)
	}))
	defer up.Close()
	dest, _ := url.Parse(up.URL)
	for _, tc := range []struct {
		mode, dsml, body, path string
		want                   bool
	}{
		{"all", "off", messagesReq, "/v1/messages", false},
		{"off", "on", messagesReq, "/api/v1/messages", true},
		{"all", "on", messagesReq, "/v1/messages/count_tokens", false},
		{"all", "on", strings.Replace(messagesReq, "warlock", "other", 1), "/v1/messages", false},
		{"turn", "on", `{"model":"warlock"}`, "/v1/messages", false},
	} {
		t.Setenv("AUDN_DSML", tc.dsml)
		h := handler(dest, tc.mode, "")
		r := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		r.Header.Set("X-Api-Key", "dummy")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if tc.want != strings.Contains(w.Body.String(), `"stop_reason":"tool_use"`) || (!tc.want && w.Body.String() != raw) {
			t.Fatal(tc.mode, tc.dsml, tc.path)
		}
	}
}
