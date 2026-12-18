package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Only measurements are exported through /trace.
type observation struct {
	continues bool
	raceable  bool
	Parallel  int       `json:"parallel,omitempty"`
	Active    int       `json:"activeCopies,omitempty"`
	Winner    int       `json:"winner,omitempty"`
	Rejected  int       `json:"rejected,omitempty"`
	Yielded   int       `json:"yielded,omitempty"`
	Admitted  int64     `json:"admitted,omitempty"`
	Queued    bool      `json:"queued,omitempty"`
	Progress  *progress `json:"progress,omitempty"`
	ID        int64     `json:"id"`
	Start     int64     `json:"start"`
	End       int64     `json:"end,omitempty"`
	First     int64     `json:"first,omitempty"`
	Status    int       `json:"status,omitempty"`
	Path      string    `json:"path"`
	Before    int       `json:"before"`
	After     int       `json:"after"`
	Replayed  int       `json:"replayed"`
	Recovered int       `json:"dsml,omitempty"`
	Hint      bool      `json:"hint"`
	Messages  int       `json:"messages"`
	Notes     int       `json:"notes"`
	Stream    bool      `json:"stream"`
}
type monitor struct {
	sync.Mutex
	seq     int64
	entries []*observation
	live    liveTurn
}

func (m *monitor) start(o *observation) {
	m.Lock()
	defer m.Unlock()
	m.seq++
	o.ID = m.seq
	m.live.start(o)
	if len(m.entries) >= 256 {
		copy(m.entries, m.entries[1:])
		m.entries = m.entries[:255]
	}
	m.entries = append(m.entries, o)
}

func (m *monitor) snapshot() []observation {
	m.Lock()
	rows := make([]observation, len(m.entries))
	for i, o := range m.entries {
		rows[i] = *o
	}
	m.Unlock()
	return rows
}
func (m *monitor) send(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(m.snapshot())
}

func (o *observation) measure(src, dst []byte) []piece {
	o.Before = len(src)
	o.After = len(dst)
	var req struct {
		Messages []sentMessage
		Stream   bool
		Model    string
		N        int
		Tools    []struct{ Type string }
		MCP      []json.RawMessage `json:"mcp_servers"`
	}
	if json.Unmarshal(src, &req) != nil {
		return nil
	}
	o.Messages = len(req.Messages)
	o.Stream = req.Stream
	o.raceable = req.Stream && req.Model == "warlock" && req.N <= 1 && len(req.MCP) == 0
	for _, tool := range req.Tools {
		if tool.Type != "" && tool.Type != "function" && tool.Type != "custom" {
			o.raceable = false
		}
	}
	if turn := throughLastTurn(req.Messages); len(turn) > 0 {
		last := turn[len(turn)-1]
		o.continues = last.Role == "tool"
		if last.Role == "user" {
			var parts []struct{ Type string }
			if json.Unmarshal(last.Content, &parts) == nil {
				for _, b := range parts {
					if b.Type == "tool_result" {
						o.continues = true
						break
					}
				}
			}
		}
	}
	for _, msg := range req.Messages {
		if msg.Role != "assistant" {
			continue
		}
		if msg.Reasoning != "" {
			o.Notes++
		}
		if !bytes.Contains(msg.Content, []byte(`"thinking"`)) {
			continue
		}
		var parts []struct{ Type string }
		if json.Unmarshal(msg.Content, &parts) == nil {
			for _, p := range parts {
				if p.Type == "thinking" {
					o.Notes++
				}
			}
		}
	}
	if !o.continues || o.Path == "/v1/messages/count_tokens" || len(dst) == 0 {
		return nil
	}
	if !bytes.Equal(src, dst) {
		req.Messages = nil
		if json.Unmarshal(dst, &req) != nil {
			return nil
		}
	}
	return sentResults(req.Messages, o.Start)
}

type timedWriter struct {
	http.ResponseWriter
	m *monitor
	o *observation
}

func (w *timedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *timedWriter) WriteHeader(code int) {
	if code >= 200 {
		w.m.Lock()
		w.o.Status = code
		w.o.First = time.Now().UnixMilli()
		w.m.Unlock()
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *timedWriter) done() {
	w.m.Lock()
	defer w.m.Unlock()
	w.o.End = time.Now().UnixMilli()
	w.o.Active = 0
	w.o.Queued = false
}
