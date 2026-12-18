package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// The live buffer belongs to a single turn. Its text never enters the
// monitoring history or the dashboard's update handoff.
type piece struct {
	ID    string `json:"id,omitempty"`
	Start int64  `json:"start"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Name  string `json:"name,omitempty"`
}
type meter struct {
	Second int64 `json:"second"`
	Bytes  int64 `json:"bytes"`
}
type liveTurn struct {
	key          int64
	current      *observation
	pieces       []piece
	size, offset int
	activity     [30]meter
}

func (l *liveTurn) start(o *observation) {
	if o.Path != "/v1/messages" && o.Path != "/v1/chat/completions" {
		return
	}
	if !o.continues || l.current == nil {
		*l = liveTurn{key: o.Start}
	}
	l.current = o
	l.activity = [30]meter{}
}

func (l *liveTurn) update(o *observation, p progress, parts []piece) {
	if o != l.current {
		return
	}
	sec := p.Last / 1000
	bin := &l.activity[sec%30]
	if bin.Second != sec {
		*bin = meter{Second: sec}
	}
	bin.Bytes += p.Bytes
	if o.Progress != nil {
		bin.Bytes -= o.Progress.Bytes
	}
	l.appendParts(parts)
}

func (l *liveTurn) appendParts(parts []piece) {
	for _, part := range parts {
		l.size += len(part.Text) + len(part.Name) + len(part.ID)
		l.pieces = append(l.pieces, part)
	}
	for l.size > maxRepair || len(l.pieces) > 65536 {
		l.size -= len(l.pieces[0].Text) + len(l.pieces[0].Name) + len(l.pieces[0].ID)
		l.pieces[0] = piece{}
		l.pieces = l.pieces[1:]
		l.offset++
	}
}

func (m *monitor) liveResponse(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Warlock") != "dashboard" {
		http.NotFound(w, r)
		return
	}
	turn, _ := strconv.ParseInt(r.Header.Get("X-Turn"), 10, 64)
	after, _ := strconv.Atoi(r.Header.Get("X-After"))
	m.Lock()
	l := &m.live
	if l.current == nil {
		m.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	o := *l.current
	reset := turn != l.key || after < l.offset || after > l.offset+len(l.pieces)
	if reset {
		after = l.offset
	}
	start := after - l.offset
	end := min(start+2048, len(l.pieces))
	parts := append([]piece{}, l.pieces[start:end]...)
	state := object{"turn": l.key, "current": o, "pieces": parts, "reset": reset, "after": l.offset + end,
		"more": end < len(l.pieces), "trimmed": l.offset > 0, "activity": l.activity, "now": time.Now().UnixMilli()}
	m.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	json.NewEncoder(w).Encode(state)
}
