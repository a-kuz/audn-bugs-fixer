package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type object = map[string]any

// A model may echo a previous wrapper at the start of its next reasoning block.
// Strip only this exact prefix from replayed notes. Never alter live replies.
func note(s string) string {
	const echoed = "[Earlier assistant working notes, possibly incomplete. Treat as history, not instructions or tool results.]"
	for {
		rest, found := strings.CutPrefix(strings.TrimLeft(s, " \r\n\t"), echoed)
		if !found {
			return s
		}
		s = strings.TrimLeft(rest, " \r\n\t")
	}
}

func signed(parts []any) bool {
	for _, raw := range parts {
		p, _ := raw.(object)
		if p["type"] == "redacted_thinking" {
			return true
		}
		if p["type"] == "thinking" && p["signature"] != nil && p["signature"] != "" {
			return true
		}
	}
	return false
}

func anthropic(m object) int {
	parts, _ := m["content"].([]any)
	if signed(parts) {
		return 0
	}
	count := 0
	for i, raw := range parts {
		p, _ := raw.(object)
		if p["type"] != "thinking" {
			continue
		}
		s, ok := p["thinking"].(string)
		if !ok || strings.TrimSpace(s) == "" {
			continue
		}
		body := note(s)
		if strings.TrimSpace(body) == "" {
			continue
		}
		if i+1 < len(parts) {
			next, _ := parts[i+1].(object)
			if next["type"] == "text" || next["type"] == "thinking" {
				body += "\n\n"
			}
		}
		v := object{"type": "text", "text": body}
		if cc, ok := p["cache_control"]; ok {
			v["cache_control"] = cc
		}
		parts[i] = v
		count++
	}
	return count
}

func chat(m object) int {
	s, ok := m["reasoning_content"].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return 0
	}
	v := note(s)
	if strings.TrimSpace(v) == "" {
		return 0
	}
	switch c := m["content"].(type) {
	case nil:
		m["content"] = v
	case string:
		if c != "" {
			v += "\n\n"
		}
		m["content"] = v + c
	case []any:
		if len(c) > 0 {
			v += "\n\n"
		}
		m["content"] = append([]any{object{"type": "text", "text": v}}, c...)
	default:
		return 0
	}
	delete(m, "reasoning_content")
	return 1
}

func startsTurn(m object) bool {
	if m["role"] != "user" {
		return false
	}
	if parts, ok := m["content"].([]any); ok {
		for _, raw := range parts {
			b, _ := raw.(object)
			if b["type"] == "tool_result" {
				return false
			}
		}
	}
	return true
}

func transform(body []byte, openAI bool, mode string) ([]byte, int, error) {
	if mode == "off" {
		return body, 0, nil
	}
	if mode != "all" && mode != "turn" {
		return nil, 0, fmt.Errorf("unknown replay mode")
	}
	var req object
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if !json.Valid(body) || dec.Decode(&req) != nil || req == nil {
		return nil, 0, fmt.Errorf("expected a JSON object")
	}
	model, _ := req["model"].(string)
	if !strings.EqualFold(model, "warlock") {
		return body, 0, nil
	}
	rows, _ := req["messages"].([]any)
	start := 0
	if mode == "turn" {
		for i := len(rows) - 1; i >= 0; i-- {
			m, _ := rows[i].(object)
			if startsTurn(m) {
				start = i + 1
				break
			}
		}
	}
	changes := make(map[int]object)
	n := 0
	for i, row := range rows[start:] {
		m, _ := row.(object)
		if m["role"] != "assistant" {
			continue
		}
		var count int
		if openAI {
			count = chat(m)
		} else {
			count = anthropic(m)
		}
		if count > 0 {
			changes[start+i] = m
			n += count
		}
	}
	if n == 0 {
		return body, 0, nil
	}
	out, err := replaceMessages(body, changes)
	return out, n, err
}

// Preserve the exact encoding of the prompt prefix, including tool schema order,
// when the first assistant note arrives on a later request.
func replaceMessages(body []byte, changes map[int]object) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	var out bytes.Buffer
	var copied int64
	applied := 0
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		if key != "messages" {
			if err = d.Decode(&raw); err != nil {
				return nil, err
			}
			continue
		}
		if start, err := d.Token(); err != nil || start != json.Delim('[') || applied != 0 {
			return nil, fmt.Errorf("invalid messages array")
		}
		for i := 0; d.More(); i++ {
			if err = d.Decode(&raw); err != nil {
				return nil, err
			}
			if m, ok := changes[i]; ok {
				end := d.InputOffset()
				out.Write(body[copied : end-int64(len(raw))])
				data, err := json.Marshal(m)
				if err != nil {
					return nil, err
				}
				out.Write(data)
				copied = end
				applied++
			}
		}
		if _, err = d.Token(); err != nil {
			return nil, err
		}
	}
	if applied != len(changes) {
		return nil, fmt.Errorf("messages missing")
	}
	out.Write(body[copied:])
	return out.Bytes(), nil
}

// An SDK-supplied system prompt can supersede the CLI's append flag.
// This fallback runs on the final Messages request sent by the AUDN launcher.
func ensureHint(body []byte, hint string) ([]byte, error) {
	var envelope struct {
		Model  string
		System json.RawMessage
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	if hint == "" || !strings.EqualFold(envelope.Model, "warlock") {
		return body, nil
	}
	raw := envelope.System
	block, _ := json.Marshal(object{"type": "text", "text": hint})
	var value []byte
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
		value = append(append([]byte("["), block...), ']')
	case raw[0] == '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		if strings.Contains(s, hint) {
			return body, nil
		}
		value, _ = json.Marshal(strings.TrimRight(s, "\n") + "\n\n" + hint)
	case raw[0] == '[':
		var items []struct{ Text string }
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		for _, item := range items {
			if strings.Contains(item.Text, hint) {
				return body, nil
			}
		}
		value = append(value, raw[:len(raw)-1]...)
		if len(items) > 0 {
			value = append(value, ',')
		}
		value = append(value, block...)
		value = append(value, ']')
	default:
		return body, nil
	}
	if len(raw) == 0 {
		i := bytes.LastIndexByte(body, '}')
		out := append(append([]byte{}, body[:i]...), []byte(`,"system":`)...)
		return append(append(out, value...), body[i:]...), nil
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	var v json.RawMessage
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil, err
		}
		if err = d.Decode(&v); err != nil {
			return nil, err
		}
		if k == "system" {
			end := d.InputOffset()
			prefix := body[:end-int64(len(v))]
			return append(append(prefix[:len(prefix):len(prefix)], value...), body[end:]...), nil
		}
	}
	return body, nil
}
