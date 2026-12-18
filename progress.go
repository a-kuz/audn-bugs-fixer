package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"
)

// Update the dashboard from upstream bytes even while a DSML suffix is pending.
type progress struct {
	Tool         bool  `json:"tool,omitempty"`
	FirstContent int64 `json:"firstContent,omitempty"`
	Signals      int   `json:"signals,omitempty"`
	SignalBytes  int   `json:"signalBytes,omitempty"`
	Bytes        int64 `json:"bytes,omitempty"`
	Last         int64 `json:"last,omitempty"`
	Content      int64 `json:"content,omitempty"`
	Thinking     int   `json:"thinking"`
	Text         int   `json:"text"`
	Args         int   `json:"args"`
	Input        *int  `json:"input,omitempty"`
	Cache        *int  `json:"cache,omitempty"`
	Output       *int  `json:"output,omitempty"`
	Finished     bool  `json:"finished,omitempty"`
}

type tap struct {
	mon       *monitor
	obs       *observation
	stream    bool
	pending   []byte
	skip      bool
	current   progress
	parts     []piece
	frameSize int
	signal    bool
}

func (m *monitor) track(r *http.Response, o *observation) {
	if r.StatusCode != 200 || r.Body == nil || (r.Header.Get("Content-Encoding") != "" && r.Header.Get("Content-Encoding") != "identity") {
		return
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "text/event-stream" && typ != "application/json" {
		return
	}
	t := &tap{mon: m, obs: o, stream: typ == "text/event-stream"}
	r.Body = &observedBody{io.TeeReader(r.Body, t), r.Body, t}
}

type observedBody struct {
	io.Reader
	io.Closer
	t *tap
}

func (b *observedBody) Read(buf []byte) (int, error) {
	n, err := b.Reader.Read(buf)
	if err == io.EOF && !b.t.stream && len(b.t.pending) > 0 {
		b.t.measure(parseObject(b.t.pending))
		if p := &b.t.current; p.Thinking+p.Text+p.Args > 0 {
			p.Content = p.Last
		}
		b.t.pending = nil
		b.t.publish()
	}
	return n, err
}

func (t *tap) Write(b []byte) (int, error) {
	n := len(b)
	t.current.Bytes += int64(n)
	t.current.Last = time.Now().UnixMilli()
	before := len(t.parts)
	for len(b) > 0 {
		line, rest, found := bytes.Cut(b, []byte("\n"))
		if !t.stream {
			line, rest, found = b, nil, false
		}
		if len(t.pending)+len(line) > maxRepair {
			t.pending = nil
			t.skip = true
		}
		if !t.skip {
			t.pending = append(t.pending, line...)
		}
		if found {
			t.frameSize += len(t.pending) + 1
			if len(bytes.TrimSpace(t.pending)) == 0 {
				if t.signal {
					t.current.Signals++
					t.current.SignalBytes += t.frameSize
				}
				t.frameSize, t.signal = 0, false
			} else if t.pending[0] == ':' {
				t.signal = true
			} else if v, ok := bytes.CutPrefix(t.pending, []byte("data:")); ok {
				event := parseObject(v)
				t.signal = event["type"] == "ping"
				t.measure(event)
			}
			t.skip = false
			t.pending = t.pending[:0]
		}
		b = rest
	}
	if len(t.parts) > before {
		if t.current.FirstContent == 0 {
			t.current.FirstContent = t.current.Last
		}
		t.current.Content = t.current.Last
	}
	t.publish()
	return n, nil
}

func (t *tap) publish() {
	p := t.current
	t.mon.Lock()
	t.mon.live.update(t.obs, p, t.parts)
	t.parts = nil
	t.obs.Progress = &p
	t.mon.Unlock()
}

func (t *tap) measure(v object) {
	if v == nil {
		return
	}
	p := &t.current
	message := v
	if v["type"] == "message_start" {
		message = obj(v["message"])
	}
	usage := obj(message["usage"])
	if val, ok := count(usage, "input_tokens"); ok {
		hit, _ := count(usage, "cache_read_input_tokens")
		made, _ := count(usage, "cache_creation_input_tokens")
		val += hit + made
		p.Input = &val
		p.Cache = &hit
	}
	if val, ok := count(usage, "prompt_tokens"); ok {
		hit, _ := count(obj(usage["prompt_tokens_details"]), "cached_tokens")
		p.Input = &val
		p.Cache = &hit
	}
	for _, k := range []string{"output_tokens", "completion_tokens"} {
		if val, ok := count(usage, k); ok {
			p.Output = &val
		}
	}
	if v["type"] == "message_stop" || v["stop_reason"] != nil {
		p.Finished = true
	}
	emit := func(kind, text, name string, ids ...string) {
		if text == "" && name == "" {
			return
		}
		part := piece{Start: t.obs.Start, Kind: kind, Text: text, Name: name}
		if len(ids) > 0 {
			part.ID = ids[0]
		}
		t.parts = append(t.parts, part)
		n := utf8.RuneCountInString(text)
		switch kind {
		case "thinking":
			p.Thinking += n
		case "text":
			p.Text += n
		case "tool":
			p.Tool = true
			p.Args += n
		}
	}
	add := func(b object) {
		if b["type"] == "tool_use" {
			name := str(b["name"])
			var args string
			if len(obj(b["input"])) > 0 {
				args = string(asJSON(b["input"]))
			}
			emit("tool", args, name, str(b["id"]))
		}
		emit("thinking", str(b["thinking"]), "")
		emit("text", str(b["text"]), "")
		if args := str(b["partial_json"]); args != "" {
			emit("tool", args, "")
		}
	}
	add(obj(v["content_block"]))
	add(obj(v["delta"]))
	parts, _ := message["content"].([]any)
	for _, raw := range parts {
		add(obj(raw))
	}
	choices, _ := v["choices"].([]any)
	for _, raw := range choices {
		c := obj(raw)
		if c["finish_reason"] != nil {
			p.Finished = true
		}
		d := obj(c["delta"])
		if d == nil {
			d = obj(c["message"])
		}
		reasoning := str(d["reasoning_content"])
		if reasoning == "" {
			reasoning = str(d["reasoning"])
		}
		emit("thinking", reasoning, "")
		emit("text", str(d["content"]), "")
		calls, _ := d["tool_calls"].([]any)
		for _, c := range calls {
			fn := obj(obj(c)["function"])
			emit("tool", str(fn["arguments"]), str(fn["name"]), str(obj(c)["id"]))
		}
	}
}

func count(v object, key string) (int, bool) {
	n, ok := v[key].(json.Number)
	if !ok {
		return 0, false
	}
	x, err := n.Int64()
	return int(x), err == nil && x >= 0
}
