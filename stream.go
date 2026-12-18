package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"maps"
	"strconv"
	"strings"
)

// All ordinary events go straight to the client. Only a potential DSML suffix
// needs both wire representations until the provider confirms a normal stop.
type eventStream struct {
	reader                 *bufio.Reader
	policy                 *toolPolicy
	record                 func(int)
	out, original, cleaned bytes.Buffer
	err                    error
	field                  string
	text                   strings.Builder
	cut, block             int
	holding                bool
	started                bool
	active                 string
	index                  int
	converted              int
}

func (s *eventStream) pass() {
	s.out.Write(s.original.Bytes())
	s.original.Reset()
	s.cleaned.Reset()
	s.holding = false
}

func (s *eventStream) Read(b []byte) (int, error) {
	for s.out.Len() == 0 {
		if s.err != nil {
			return 0, s.err
		}
		if s.policy == nil {
			return s.reader.Read(b)
		}
		var frame bytes.Buffer
		var continuation bool
		for {
			line, err := s.reader.ReadSlice('\n')
			frame.Write(line)
			if frame.Len()+s.original.Len() > maxRepair || (err != nil && err != bufio.ErrBufferFull) {
				s.pass()
				s.out.Write(frame.Bytes())
				s.policy = nil
				if err != bufio.ErrBufferFull {
					s.err = err
				}
				break
			}
			if !continuation && err == nil && (bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n"))) {
				if !s.event(frame.Bytes()) {
					s.pass()
					s.out.Write(frame.Bytes())
					s.policy = nil
				}
				break
			}
			continuation = err == bufio.ErrBufferFull
		}
	}
	return s.out.Read(b)
}

func eventData(frame []byte) []byte {
	var parts [][]byte
	for len(frame) > 0 {
		var line []byte
		line, frame, _ = bytes.Cut(frame, []byte("\n"))
		if v, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			parts = append(parts, bytes.TrimSpace(v))
		}
	}
	return bytes.Join(parts, []byte("\n"))
}

func wire(msg object) []byte {
	var b bytes.Buffer
	if typ := str(msg["type"]); typ != "" {
		b.WriteString("event: " + typ + "\n")
	}
	b.WriteString("data: ")
	b.Write(asJSON(msg))
	b.WriteString("\n\n")
	return b.Bytes()
}

// A marker can straddle arbitrary deltas. Restore a false prefix verbatim.
func (s *eventStream) add(m object, field string) bool {
	v := str(m[field])
	if v == "" {
		return true
	}
	if s.field != field {
		if s.holding {
			return strings.TrimSpace(v) == ""
		}
		s.field = field
		s.text.Reset()
	}
	n := s.text.Len()
	if n+len(v) > maxRepair {
		return false
	}
	s.text.WriteString(v)
	all := s.text.String()
	if s.holding {
		tail := all[s.cut:]
		if strings.HasPrefix(tail, dsmlStart) || strings.HasPrefix(dsmlStart, tail) {
			m[field] = ""
			return true
		}
		s.pass()
	}
	i := strings.Index(v, dsmlStart)
	if i < 0 {
		i = strings.LastIndexByte(v, '<')
		if i < 0 || !strings.HasPrefix(dsmlStart, v[i:]) {
			return true
		}
	}
	s.holding = true
	s.cut = n + i
	s.block = s.index
	m[field] = v[:i]
	return true
}

func (s *eventStream) complete(frame []byte) bool {
	if s.converted == 0 {
		return false
	}
	s.out.Write(s.cleaned.Bytes())
	s.out.Write(frame)
	s.record(s.converted)
	s.policy = nil
	return true
}

func (s *eventStream) event(frame []byte) bool {
	data := eventData(frame)
	if len(data) == 0 {
		s.out.Write(frame)
		return true
	}
	if s.policy.chat && string(data) == "[DONE]" {
		return s.complete(frame)
	}
	msg := parseObject(data)
	if msg == nil || msg["error"] != nil || strings.ContainsAny(str(msg["type"]), "\r\n") {
		return false
	}
	if !s.policy.chat {
		switch msg["type"] {
		case "ping":
			s.out.Write(frame)
			return true
		case "message_stop":
			return s.complete(frame)
		}
		if s.converted != 0 || !s.message(msg) {
			return false
		}
	} else if !s.chatChunk(msg) {
		return false
	}
	if !s.holding {
		s.out.Write(frame)
	} else {
		s.original.Write(frame)
		// Suppress deltas whose only content moved into the tool arguments.
		if msg["type"] == "content_block_delta" {
			if d := obj(msg["delta"]); len(d) == 2 && d[s.field] == "" {
				return true
			}
		}
		if choices, _ := msg["choices"].([]any); s.policy.chat && len(choices) == 1 && msg["usage"] == nil {
			c := obj(choices[0])
			if d := obj(c["delta"]); len(d) == 1 && d[s.field] == "" && c["finish_reason"] == nil && c["logprobs"] == nil {
				return true
			}
		}
		s.cleaned.Write(wire(msg))
	}
	return true
}

func (s *eventStream) message(msg object) bool {
	typ := str(msg["type"])
	if typ == "message_start" {
		if s.started {
			return false
		}
		s.started = true
		m := obj(msg["message"])
		content, _ := m["content"].([]any)
		return len(content) == 0 && m["role"] == "assistant"
	}
	if !s.started {
		return false
	}
	if typ == "message_delta" {
		d := obj(msg["delta"])
		if s.active != "" || !s.holding || d["stop_reason"] != "end_turn" {
			return false
		}
		_, calls := s.policy.recover(s.text.String())
		if len(calls) == 0 {
			return false
		}
		for i, c := range calls {
			t := c.tool()
			t["input"] = object{}
			s.cleaned.Write(wire(object{"type": "content_block_start", "index": s.index + i, "content_block": t}))
			s.cleaned.Write(wire(object{"type": "content_block_delta", "index": s.index + i, "delta": object{"type": "input_json_delta", "partial_json": string(asJSON(c.input))}}))
			s.cleaned.Write(wire(object{"type": "content_block_stop", "index": s.index + i}))
		}
		s.converted = len(calls)
		d["stop_reason"] = "tool_use"
		return true
	}
	if msg["index"] != json.Number(strconv.Itoa(s.index)) {
		return false
	}
	switch typ {
	case "content_block_start":
		m := obj(msg["content_block"])
		field := str(m["type"])
		if s.active != "" || (field != "thinking" && field != "text") || (m["signature"] != nil && m["signature"] != "") {
			return false
		}
		if !s.holding {
			s.field = ""
		}
		s.active = field
		if s.holding {
			return strings.TrimSpace(str(m[field])) == ""
		}
		return s.add(m, field)
	case "content_block_delta":
		d := obj(msg["delta"])
		if d["signature"] != nil && d["signature"] != "" {
			return false
		}
		if d["type"] == "signature_delta" {
			return s.active == "thinking" && d["signature"] == ""
		}
		if s.active == "" || d["type"] != s.active+"_delta" {
			return false
		}
		if s.holding && s.active == s.field && s.index != s.block {
			return strings.TrimSpace(str(d[s.active])) == ""
		}
		return s.add(d, s.active)
	case "content_block_stop":
		if s.active == "" {
			return false
		}
		s.active = ""
		s.index++
		return true
	}
	return false
}

func (s *eventStream) chatChunk(msg object) bool {
	choices, ok := msg["choices"].([]any)
	if !ok {
		return false
	}
	if len(choices) == 0 {
		return msg["usage"] != nil
	}
	if len(choices) != 1 || s.converted != 0 {
		return false
	}
	choice := obj(choices[0])
	d := obj(choice["delta"])
	if choice["index"] != json.Number("0") || d == nil || invalidChatDelta(d) || (d["role"] != nil && d["role"] != "assistant") {
		return false
	}
	for _, k := range []string{"reasoning_content", "reasoning", "content"} {
		if !s.add(d, k) {
			return false
		}
	}
	if choice["finish_reason"] == nil {
		return true
	}
	if !s.holding || choice["finish_reason"] != "stop" {
		return false
	}
	_, calls := s.policy.recover(s.text.String())
	if len(calls) == 0 {
		return false
	}
	tools := maps.Clone(msg)
	delete(tools, "usage")
	tools["choices"] = []object{{"index": 0, "delta": object{"tool_calls": functions(calls, true)}, "finish_reason": nil}}
	s.cleaned.Write(wire(tools))
	choice["finish_reason"] = "tool_calls"
	s.converted = len(calls)
	return true
}
