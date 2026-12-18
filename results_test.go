package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"testing"
)

func TestSentResultOnWire(t *testing.T) {
	var mon monitor
	o := &observation{Start: 5, Path: "/v1/messages", Replayed: 2}
	dst := strings.Replace(sample, `"content":"result"`, `"content":"changed-on-wire"`, 1)
	got := o.measure([]byte(sample), []byte(dst))
	mon.start(o)
	trace := mon.onSent(o, got)
	trace.WroteRequest(httptrace.WroteRequestInfo{Err: io.ErrClosedPipe})
	if len(liveRead(t, &mon, resultFrame{}).Pieces) != 0 {
		t.Fatal("failed write recorded")
	}
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	a := liveRead(t, &mon, resultFrame{})
	if len(a.Pieces) != 1 || a.Pieces[0].Kind != "result" {
		t.Fatal(a)
	}
	result := parseObject([]byte(a.Pieces[0].Text))
	if result["result"] != "changed-on-wire" || result["name"] != "read" || result["id"] != "call_a" || obj(result["input"])["seq"] != json.Number("9007199254740993") || strings.Contains(a.Pieces[0].Text, "reminder") {
		t.Fatal(result)
	}
}

func TestResultFollowedBySystem(t *testing.T) {
	for _, ending := range []string{`,{"role":"system","content":[{"type":"text","text":"late"}]}`, `,{"role":"system","content":"one"},{"role":"system","content":"two"}`} {
		raw := []byte(strings.TrimSuffix(sample, "]}") + ending + "]}")
		dst, _, err := transform(raw, false, "all")
		if err != nil {
			t.Fatal(err)
		}
		o := &observation{Start: 5, Path: "/v1/messages"}
		got := o.measure(raw, dst)
		if !o.continues || o.Messages != strings.Count(string(raw), `"role"`) || len(got) != 1 || parseObject([]byte(got[0].Text))["result"] != "result" || !strings.Contains(string(dst), ending) {
			t.Fatal(o, got)
		}
		next := []byte(strings.TrimSuffix(string(raw), "]}") + `,{"role":"user","content":"new"}]}`)
		o = &observation{}
		if len(o.measure(next, next)) != 0 || o.continues {
			t.Fatal("crossed a turn boundary")
		}
	}
}

func TestPairedResultHTTP(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"/v1/messages", sample},
		{"/v1/chat/completions", `{"model":"warlock","messages":[{"role":"assistant","tool_calls":[{"id":"call_a","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_a","content":"result"}]}`},
	} {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "result") {
				t.Error("empty forwarded request")
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, "{}")
		}))
		dest, _ := url.Parse(up.URL)
		server := httptest.NewServer(handler(dest, "all", ""))
		req, _ := http.NewRequest("POST", server.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Api-Key", "placeholder-key")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		req, _ = http.NewRequest("GET", server.URL+"/live", nil)
		req.Header.Set("X-Warlock", "dashboard")
		res, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var state resultFrame
		err = json.NewDecoder(res.Body).Decode(&state)
		res.Body.Close()
		up.Close()
		server.Close()
		if err != nil || len(state.Pieces) != 1 {
			t.Fatal(tc.path, err, state)
		}
		pair := parseObject([]byte(state.Pieces[0].Text))
		if pair["id"] != "call_a" || pair["result"] != "result" || strings.Contains(state.Pieces[0].Text, "placeholder-key") {
			t.Fatal(pair)
		}
	}
}
func TestFirstContentTime(t *testing.T) {
	var mon monitor
	o := &observation{Start: 1, Path: "/v1/messages"}
	mon.start(o)
	tap := tap{mon: &mon, obs: o, stream: true}
	tap.Write([]byte(": keepalive\n\n"))
	tap.Write(wire(object{"type": "message_start", "message": object{}}))
	tap.Write(wire(object{"type": "content_block_start", "content_block": object{"type": "thinking", "thinking": ""}}))
	if o.Progress.FirstContent != 0 {
		t.Fatal("overhead counted as generation")
	}
	tap.Write(wire(object{"type": "content_block_delta", "delta": object{"thinking": "note"}}))
	if o.Progress.FirstContent <= 0 || o.Progress.FirstContent != o.Progress.Content {
		t.Fatal("missing initial time")
	}
	tap.current.FirstContent = 10
	tap.Write(wire(object{"type": "content_block_delta", "delta": object{"text": "part"}}))
	if o.Progress.FirstContent != 10 || o.Progress.Content <= 10 {
		t.Fatal("timestamp replaced")
	}
}
