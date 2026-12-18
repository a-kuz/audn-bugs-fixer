package main

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestProgress(t *testing.T) {
	var m monitor
	o := &observation{}
	p := tap{mon: &m, obs: o, stream: true}
	add := func(v object) {
		for _, b := range wire(v) {
			p.Write([]byte{b})
		}
	}
	add(object{"type": "message_start", "message": object{"usage": object{"input_tokens": 11, "cache_read_input_tokens": 88, "cache_creation_input_tokens": 1}}})
	if o.Progress == nil || *o.Progress.Input != 100 || *o.Progress.Cache != 88 || o.Progress.Content != 0 {
		t.Fatal(o.Progress)
	}
	add(object{"type": "content_block_delta", "delta": object{"type": "thinking_delta", "thinking": "ёжик"}})
	stamp := o.Progress.Content
	if stamp == 0 || o.Progress.Thinking != 4 {
		t.Fatal(o.Progress)
	}
	p.Write([]byte(": keepalive\r\n\r\n"))
	add(object{"type": "ping"})
	if o.Progress.Content != stamp {
		t.Fatal("ping counted as generation")
	}
	add(object{"type": "content_block_delta", "delta": object{"type": "text_delta", "text": "ok"}})
	add(object{"type": "content_block_delta", "delta": object{"type": "input_json_delta", "partial_json": "{}"}})
	add(object{"type": "message_delta", "delta": object{"stop_reason": "end_turn"}, "usage": object{"output_tokens": 5}})
	add(object{"type": "message_stop"})
	if !o.Progress.Finished || *o.Progress.Output != 5 || *o.Progress.Input != 100 || o.Progress.Text != 2 || o.Progress.Args != 2 || bytes.Contains(asJSON(o), []byte("ёжик")) {
		t.Fatal(o.Progress)
	}
}

func TestProgressWire(t *testing.T) {
	for _, tc := range []struct{ typ, raw string }{
		{"application/json", `{"choices":[{"message":{"content":"hi","reasoning_content":"note"},"finish_reason":"stop"}],"usage":{"prompt_tokens":42,"completion_tokens":12,"prompt_tokens_details":{"cached_tokens":30}}}`},
		{"text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"hi\",\"reasoning_content\":\"note\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":12,\"prompt_tokens_details\":{\"cached_tokens\":30}}}\n\ndata: [DONE]\n\n"},
	} {
		r := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.raw)), Header: http.Header{"Content-Type": {tc.typ}}}
		var mon monitor
		o := &observation{}
		mon.track(r, o)
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		p := o.Progress
		if err != nil || string(b) != tc.raw || p == nil || !p.Finished || p.Bytes != int64(len(b)) || p.Text != 2 || p.Thinking != 4 || *p.Input != 42 || *p.Cache != 30 || *p.Output != 12 {
			t.Fatal(p, err)
		}
	}
}
