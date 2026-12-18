package main

import (
	"encoding/json"
	"net/http/httptrace"
	"sync"
)

// Collect only the tool results appended to this request. A transcript can
// contain older results from multiple turns and unrelated user messages.
type sentMessage struct {
	Role      string
	Reasoning string `json:"reasoning_content"`
	Content   json.RawMessage
	Calls     []struct {
		ID       string
		Function struct{ Name, Arguments string }
	} `json:"tool_calls"`
	ToolID string `json:"tool_call_id"`
}

type toolPair struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input"`
	Result json.RawMessage `json:"result"`
	Error  bool            `json:"error,omitempty"`
}

func throughLastTurn(rows []sentMessage) []sentMessage {
	for len(rows) > 0 && rows[len(rows)-1].Role == "system" {
		rows = rows[:len(rows)-1]
	}
	return rows
}

func sentResults(rows []sentMessage, start int64) []piece {
	rows = throughLastTurn(rows)
	i := len(rows) - 1
	for i >= 0 && (rows[i].Role == "tool" || rows[i].Role == "user") {
		i--
	}
	if i < 0 || i == len(rows)-1 || rows[i].Role != "assistant" {
		return nil
	}
	calls := map[string]toolPair{}
	for j := i; j >= 0 && rows[j].Role == "assistant"; j-- {
		for _, c := range rows[j].Calls {
			args := json.RawMessage(c.Function.Arguments)
			if !json.Valid(args) {
				args = asJSON(c.Function.Arguments)
			}
			calls[c.ID] = toolPair{ID: c.ID, Name: c.Function.Name, Input: args}
		}
		var blocks []struct {
			Type, ID, Name string
			Input          json.RawMessage
		}
		if json.Unmarshal(rows[j].Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "tool_use" {
					calls[b.ID] = toolPair{ID: b.ID, Name: b.Name, Input: b.Input}
				}
			}
		}
	}
	var parts []piece
	add := func(id string, content json.RawMessage, failed bool) {
		pair, ok := calls[id]
		if !ok || id == "" {
			return
		}
		pair.Result = content
		pair.Error = failed
		parts = append(parts, piece{Start: start, Kind: "result", Text: string(asJSON(pair))})
		delete(calls, id)
	}
	for _, msg := range rows[i+1:] {
		if msg.Role == "tool" {
			add(msg.ToolID, msg.Content, false)
			continue
		}
		var blocks []struct {
			Type    string
			ID      string `json:"tool_use_id"`
			Content json.RawMessage
			Error   bool `json:"is_error"`
		}
		if json.Unmarshal(msg.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "tool_result" {
					add(b.ID, b.Content, b.Error)
				}
			}
		}
	}
	return parts
}

func (m *monitor) onSent(o *observation, parts []piece) *httptrace.ClientTrace {
	var once sync.Once
	return &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err != nil {
			return
		}
		once.Do(func() {
			m.Lock()
			defer m.Unlock()
			if m.live.current == o {
				m.live.appendParts(parts)
			}
		})
	}}
}
