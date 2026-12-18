package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

type resultFrame struct {
	Turn           int64
	After          int
	Pieces         []piece
	Reset, Trimmed bool
	Current        observation
	Activity       [30]meter
}

func liveRead(t *testing.T, m *monitor, last resultFrame) resultFrame {
	t.Helper()
	r := httptest.NewRequest("GET", "/live", nil)
	r.Header.Set("X-Warlock", "dashboard")
	r.Header.Set("X-Turn", strconv.FormatInt(last.Turn, 10))
	r.Header.Set("X-After", strconv.Itoa(last.After))
	w := httptest.NewRecorder()
	m.liveResponse(w, r)
	var f resultFrame
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &f) != nil {
		t.Fatalf("bad snapshot %d", w.Code)
	}
	return f
}
func TestLive(t *testing.T) {
	m := &monitor{}
	o := &observation{Start: 50, Path: "/v1/messages"}
	m.start(o)
	tr := tap{mon: m, obs: o, stream: true}
	ping := []byte(": heartbeat\n\n")
	tr.Write(ping)
	a := liveRead(t, m, resultFrame{})
	if !a.Reset || a.Current.Progress.Content != 0 || a.Current.Progress.Signals != 1 || a.Current.Progress.SignalBytes != len(ping) || a.After != 0 {
		t.Fatal(a)
	}
	value := "фрагмент <script>"
	for _, b := range wire(object{"type": "content_block_delta", "delta": object{"type": "thinking_delta", "thinking": value}}) {
		tr.Write([]byte{b})
	}
	b := liveRead(t, m, a)
	if b.Reset || len(b.Pieces) != 1 || b.Pieces[0].Text != value || b.Pieces[0].Kind != "thinking" || b.Current.Progress.Thinking != len([]rune(value)) {
		t.Fatal(b)
	}
	if len(liveRead(t, m, b).Pieces) > 0 {
		t.Fatal("cursor replayed content")
	}
	w := httptest.NewRecorder()
	m.send(w)
	if strings.Contains(w.Body.String(), "фрагмент") {
		t.Fatal("response copied to trace")
	}
	o2 := &observation{Start: 80, Path: "/v1/messages"}
	o2.measure([]byte(sample), nil)
	m.start(o2)
	t2 := tap{mon: m, obs: o2, stream: true}
	t2.Write(wire(object{"type": "content_block_start", "content_block": object{"type": "tool_use", "name": "Read", "input": object{}}}))
	t2.Write(wire(object{"type": "content_block_delta", "delta": object{"type": "input_json_delta", "partial_json": "{}"}}))
	c := liveRead(t, m, b)
	if c.Turn != 50 || c.Current.Start != 80 || len(c.Pieces) != 2 || c.Pieces[0].Name != "Read" || c.Pieces[1].Text != "{}" {
		t.Fatal(c)
	}
	m.start(&observation{Path: "/v1/messages/count_tokens", Start: 85})
	if liveRead(t, m, c).Current.Start != 80 {
		t.Fatal("count_tokens switched live view")
	}
	o3 := &observation{Start: 100, Path: "/v1/chat/completions"}
	m.start(o3)
	tr.Write(wire(object{"type": "content_block_delta", "delta": object{"thinking": "stale"}}))
	d := liveRead(t, m, c)
	if !d.Reset || len(d.Pieces) != 0 || d.Turn != 100 {
		t.Fatal("stale live turn")
	}
	t3 := tap{mon: m, obs: o3, stream: true}
	t3.Write([]byte(chatFrame(object{"content": "OK"}, nil)))
	if got := liveRead(t, m, d); len(got.Pieces) != 1 || got.Pieces[0].Text != "OK" {
		t.Fatal(got)
	}
}
func TestLiveAccess(t *testing.T) {
	dest, _ := url.Parse("http://127.0.0.1")
	server := httptest.NewServer(handler(dest, "all", ""))
	defer server.Close()
	for _, tc := range []struct {
		header string
		want   int
	}{{"", 204}, {"Host", 404}, {"Origin", 403}, {"Sec-Fetch-Site", 404}, {"X-Warlock", 404}} {
		r, _ := http.NewRequest("GET", server.URL+"/live", nil)
		if tc.header != "X-Warlock" {
			r.Header.Set("X-Warlock", "dashboard")
		}
		if tc.header == "Host" {
			r.Host = "test.invalid"
		} else if tc.header != "" {
			r.Header.Set(tc.header, "other")
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Error(tc.header, res.StatusCode)
		}
	}
}
