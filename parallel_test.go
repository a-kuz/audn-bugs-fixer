package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testPool(t *testing.T, limit int) slots {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "limit"), []byte(fmt.Sprint(limit)), 0600); err != nil {
		t.Fatal(err)
	}
	return slots(dir)
}
func testParallel(t *testing.T, p slots, up http.HandlerFunc) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(up)
	target, _ := url.Parse(upstream.URL + "/api")
	proxy := httptest.NewServer(slotHandler(target, "all", "", p))
	t.Cleanup(func() { proxy.Close(); upstream.Close() })
	return proxy
}
func postRace(t *testing.T, s *httptest.Server, path, payload string) *http.Response {
	t.Helper()
	r, _ := http.NewRequest("POST", s.URL+path, strings.NewReader(payload))
	r.Header.Set("X-Api-Key", "dummy")
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}
func traces(t *testing.T, s *httptest.Server) []observation {
	t.Helper()
	res, err := s.Client().Get(s.URL + "/trace")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out []observation
	if json.NewDecoder(res.Body).Decode(&out) != nil {
		t.Fatal("trace decode")
	}
	return out
}
func hit(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("no upstream signal")
	}
}
func TestWinnerAlone(t *testing.T) {
	for _, chat := range []bool{false, true} {
		t.Run(fmt.Sprint(chat), func(t *testing.T) {
			p := testPool(t, 3)
			var count atomic.Int32
			ready := make(chan struct{}, 3)
			canceled := make(chan struct{}, 3)
			sendEnd := make(chan struct{})
			route, raw := "/v1/messages", sample
			win := anthStart() + anthBlock(0, "thinking", "winner")
			end := anthEnd("end_turn")
			if chat {
				route = "/v1/chat/completions"
				raw = `{"model":"warlock","stream":true,"messages":[]}`
				win = chatFrame(object{"role": "assistant", "tool_calls": []any{object{"index": 0, "function": object{"name": "winner"}}}}, nil)
				end = chatFrame(object{}, "tool_calls") + "data: [DONE]\n\n"
			}
			expected, _, _ := transform([]byte(raw), chat, "all")
			proxy := testParallel(t, p, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if !bytes.Equal(b, expected) || r.Header.Get("X-Api-Key") != "dummy" {
					t.Error("wrong request")
				}
				n := count.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if n <= 2 {
					io.WriteString(w, ": keepalive\r\n\r\n")
					if chat {
						io.WriteString(w, chatFrame(object{"role": "assistant", "content": ""}, nil))
					} else {
						io.WriteString(w, strings.Replace(anthStart(), "msg_test", "loser", 1))
					}
					w.(http.Flusher).Flush()
					ready <- struct{}{}
					<-r.Context().Done()
					canceled <- struct{}{}
					return
				}
				for range 2 {
					select {
					case <-ready:
					case <-r.Context().Done():
						return
					}
				}
				for _, b := range []byte(win) {
					w.Write([]byte{b})
					w.(http.Flusher).Flush()
				}
				select {
				case <-sendEnd:
				case <-r.Context().Done():
					return
				}
				io.WriteString(w, end)
			})
			res := postRace(t, proxy, route, raw)
			for range 2 {
				hit(t, canceled)
			}
			got := make([]byte, len(win))
			if _, err := io.ReadFull(res.Body, got); err != nil {
				t.Fatal(err)
			}
			obs := traces(t, proxy)[0]
			if obs.Winner == 0 || obs.Parallel != 3 || obs.Active != 1 || obs.Progress == nil || obs.Progress.FirstContent == 0 {
				t.Fatalf("%+v", obs)
			}
			close(sendEnd)
			rest, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.ReplaceAll(string(got)+string(rest), ": keepalive\n\n", "")
			if body != win+end {
				t.Fatalf("mixed or missing data: %s", body)
			}
			res.Body.Close()
			if count.Load() != 3 {
				t.Fatal(count.Load())
			}
		})
	}
}
func TestRaceDSML(t *testing.T) {
	var n atomic.Int32
	ready := make(chan struct{}, 2)
	s := testParallel(t, testPool(t, 3), func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		switch n.Add(1) {
		case 1:
			w.WriteHeader(429)
			io.WriteString(w, "quota")
			ready <- struct{}{}
		case 2:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, anthStart()+"event: error\ndata: {\"type\":\"error\",\"error\":{}}\n\n")
			ready <- struct{}{}
		default:
			for range 2 {
				select {
				case <-ready:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, anthStart()+anthBlock(0, "thinking", "winner\n", example)+anthEnd("end_turn"))
		}
	})
	res := postRace(t, s, "/v1/messages", messagesReq)
	b, err := io.ReadAll(res.Body)
	if err != nil || bytes.Count(b, []byte(`"name":"Bash"`)) != 1 || bytes.Contains(b, []byte("DSML")) || bytes.Contains(b, []byte("quota")) || bytes.Contains(b, []byte("event: error")) {
		t.Fatal(string(b), err)
	}
	if a := traces(t, s); len(a) != 1 || a[0].Recovered != 1 || a[0].Winner == 0 {
		t.Fatal(a)
	}
}
func TestRaceSlotPressure(t *testing.T) {
	p := testPool(t, 3)
	ready := make(chan struct{}, 3)
	done := make(chan struct{}, 3)
	s := testParallel(t, p, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, ": keepalive\n\n")
		w.(http.Flusher).Flush()
		ready <- struct{}{}
		<-r.Context().Done()
		done <- struct{}{}
	})
	res := postRace(t, s, "/v1/messages", sample)
	for range 3 {
		hit(t, ready)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for range 2 {
		f, err := p.acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		hit(t, done)
	}
	if f, _ := p.try(); f != nil {
		f.Close()
		t.Fatal("overbooked")
	}
	a := traces(t, s)[0]
	if a.Yielded != 2 || a.Active != 1 {
		t.Fatal(a)
	}
	res.Body.Close()
	hit(t, done)
}
func TestRaceAllRejected(t *testing.T) {
	p := testPool(t, 3)
	f, _ := p.try()
	defer f.Close()
	s := testParallel(t, p, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(429)
		io.WriteString(w, "quota")
	})
	res := postRace(t, s, "/v1/messages", sample)
	b, err := io.ReadAll(res.Body)
	obs := traces(t, s)[0]
	if err != nil || res.StatusCode != 429 || res.Header.Get("Retry-After") != "3" || string(b) != "quota" || obs.Rejected != 2 || obs.Parallel != 2 || obs.Winner != 0 {
		t.Fatal(res.Status, err, string(b), obs)
	}
}
func TestRaceScope(t *testing.T) {
	p := testPool(t, 3)
	var calls atomic.Int32
	s := testParallel(t, p, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		calls.Add(1)
		w.Write([]byte("ok"))
	})
	for _, test := range []struct{ path, body string }{
		{"/v1/messages/count_tokens", sample}, {"/v1/messages", strings.Replace(sample, "warlock", "other", 1)},
		{"/v1/messages", `{"model":"warlock"}`}, {"/v1/chat/completions", `{"model":"warlock","stream":true,"n":2}`},
		{"/v1/messages", `{"model":"warlock","stream":true,"tools":[{"type":"server"}]}`},
		{"/v1/messages", `{"model":"warlock","stream":true,"mcp_servers":[{}]}`},
	} {
		r := postRace(t, s, test.path, test.body)
		io.Copy(io.Discard, r.Body)
		if calls.Swap(0) != 1 {
			t.Fatal(test.path, test.body)
		}
	}
	os.WriteFile(filepath.Join(string(p), "limit"), []byte("1"), 0600)
	r := postRace(t, s, "/v1/messages", sample)
	io.Copy(io.Discard, r.Body)
	if calls.Load() != 1 {
		t.Fatal("limit was not reloaded")
	}
}

func TestRaceClientDisconnect(t *testing.T) {
	p := testPool(t, 3)
	ready := make(chan struct{}, 3)
	done := make(chan struct{}, 3)
	s := testParallel(t, p, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthStart()+string(wire(object{"type": "ping"})))
		w.(http.Flusher).Flush()
		ready <- struct{}{}
		<-r.Context().Done()
		done <- struct{}{}
	})
	res := postRace(t, s, "/v1/messages", sample)
	for range 3 {
		hit(t, ready)
	}
	res.Body.Close()
	for range 3 {
		hit(t, done)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for range 3 {
		f, err := p.acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
	}
	if a := traces(t, s)[0]; a.Winner != 0 || a.End == 0 || a.Active != 0 {
		t.Fatal(a)
	}
	_, err := p.acquire(ctx)
	if err != context.DeadlineExceeded {
		t.Fatal(err)
	}
}

func TestRaceSlowHTTPFailure(t *testing.T) {
	var n atomic.Int32
	blocked := make(chan struct{})
	s := testParallel(t, testPool(t, 2), func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if n.Add(1) == 1 {
			w.WriteHeader(503)
			w.(http.Flusher).Flush()
			close(blocked)
			<-r.Context().Done()
			return
		}
		<-blocked
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthStart()+anthBlock(0, "text", "ok")+anthEnd("end_turn"))
	})
	res := postRace(t, s, "/v1/messages", sample)
	b, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Contains(b, []byte(`"text":"ok"`)) {
		t.Fatal(err, string(b))
	}
}

func TestRaceEmptyAndFailed(t *testing.T) {
	s := testParallel(t, testPool(t, 3), func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthStart()+"event: error\ndata: {\"type\":\"error\",\"error\":{}}\n\n")
	})
	res := postRace(t, s, "/v1/messages", sample)
	b, err := io.ReadAll(res.Body)
	if err != nil || bytes.Count(b, []byte("event: error")) != 1 || traces(t, s)[0].Winner != 0 {
		t.Fatal(err, string(b))
	}
}

// HTTP/2 multiplexes the copies. Exercise flow control beyond a single
// window after both losing streams have been reset on the same connection.
func TestRaceHTTP2(t *testing.T) {
	p := testPool(t, 3)
	lease, err := p.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	payload := bytes.Repeat([]byte("x"), 392274)
	start := anthStart() + anthBlock(0, "thinking", "first")
	rest := anthBlock(1, "text", strings.Repeat("x", 5<<20)) + anthEnd("end_turn")
	canceled := make(chan struct{}, 2)
	ready := make(chan struct{}, 2)
	var n atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/warm" {
			w.WriteHeader(204)
			return
		}
		b, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(b, payload) || r.ProtoMajor != 2 {
			t.Error("wrong request", err, r.ProtoMajor, len(b))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n.Add(1) < 3 {
			io.WriteString(w, anthStart())
			w.(http.Flusher).Flush()
			ready <- struct{}{}
			<-r.Context().Done()
			canceled <- struct{}{}
			return
		}
		for range 2 {
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, start)
		w.(http.Flusher).Flush()
		for range 2 {
			select {
			case <-canceled:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, rest)
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	defer upstream.Close()
	client := upstream.Client()
	probe, err := client.Get(upstream.URL + "/warm")
	if err != nil {
		t.Fatal(err)
	}
	probe.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", upstream.URL+"/v1/messages", bytes.NewReader(payload))
	tr := parallelTransport{base: client.Transport, pool: p, body: payload, mon: &monitor{}, obs: &observation{}}
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || string(b) != start+rest {
		t.Fatal("HTTP/2 winner truncated", err, len(b))
	}
}
