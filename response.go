package main

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const maxRepair = 8 << 20

func parseObject(b []byte) object {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	m, _ := v.(object)
	return m
}
func obj(v any) object { m, _ := v.(object); return m }
func str(v any) string { s, _ := v.(string); return s }
func invalidChatDelta(m object) bool {
	for _, field := range []string{"content", "reasoning_content", "reasoning"} {
		if _, ok := m[field].(string); !ok && m[field] != nil {
			return true
		}
	}

	for _, key := range []string{"tool_calls", "function_call", "refusal"} {
		if v := m[key]; v != nil {
			if a, ok := v.([]any); !ok || len(a) > 0 {
				return true
			}
		}
	}
	return false
}

func (p *toolPolicy) repairJSON(raw []byte) ([]byte, int) {
	if !bytes.Contains(raw, []byte("DSML")) {
		return raw, 0
	}
	reply := parseObject(raw)
	if reply == nil || reply["error"] != nil {
		return raw, 0
	}
	var calls []invocation
	if p.chat {
		choices, _ := reply["choices"].([]any)
		if len(choices) != 1 {
			return raw, 0
		}
		choice := obj(choices[0])
		m := obj(choice["message"])
		if choice["finish_reason"] != "stop" || m["role"] != "assistant" || invalidChatDelta(m) {
			return raw, 0
		}
		for _, field := range []string{"content", "reasoning_content", "reasoning"} {
			s := str(m[field])
			if strings.TrimSpace(s) == "" {
				continue
			}
			prefix, got := p.recover(s)
			if len(got) == 0 {
				return raw, 0
			}
			m[field] = prefix
			if field == "content" && prefix == "" {
				m[field] = nil
			}
			calls = got
			break
		}
		if len(calls) == 0 {
			return raw, 0
		}
		m["tool_calls"] = functions(calls, false)
		choice["finish_reason"] = "tool_calls"
	} else {
		parts, _ := reply["content"].([]any)
		if reply["role"] != "assistant" || reply["stop_reason"] != "end_turn" || signed(parts) {
			return raw, 0
		}
		last := -1
		for i, b := range parts {
			m := obj(b)
			field := str(m["type"])
			if field != "thinking" && field != "text" {
				return raw, 0
			}
			if strings.TrimSpace(str(m[field])) != "" {
				last = i
			}
		}
		if last < 0 {
			return raw, 0
		}
		m := obj(parts[last])
		field := str(m["type"])
		prefix, got := p.recover(str(m[field]))
		if len(got) == 0 {
			return raw, 0
		}
		calls = got
		m[field] = prefix
		if prefix == "" {
			parts = append(parts[:last], parts[last+1:]...)
		}
		for _, c := range calls {
			parts = append(parts, c.tool())
		}
		reply["content"] = parts
		reply["stop_reason"] = "tool_use"
	}
	return asJSON(reply), len(calls)
}

type responseBody struct {
	io.Reader
	io.Closer
}

func (p *toolPolicy) modify(res *http.Response, record func(int)) error {
	if res.StatusCode != http.StatusOK || res.Body == nil || (res.Header.Get("Content-Encoding") != "" && res.Header.Get("Content-Encoding") != "identity") {
		return nil
	}
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	switch typ {
	case "text/event-stream":
		s := &eventStream{reader: bufio.NewReader(res.Body), policy: p, record: record}
		res.Body = responseBody{s, res.Body}
	case "application/json":
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxRepair+1))
		if err != nil {
			res.Body.Close()
			return err
		}
		if len(raw) > maxRepair {
			res.Body = responseBody{io.MultiReader(bytes.NewReader(raw), res.Body), res.Body}
			return nil
		}
		res.Body.Close()
		got, n := p.repairJSON(raw)
		res.Body = io.NopCloser(bytes.NewReader(got))
		if n == 0 {
			return nil
		}
		record(n)
	default:
		return nil
	}
	res.ContentLength = -1
	for _, h := range []string{"Content-Length", "Content-MD5", "ETag", "Digest", "Content-Digest"} {
		res.Header.Del(h)
	}
	return nil
}
