package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"time"
)

type parallelTransport struct {
	base http.RoundTripper
	pool slots
	body []byte
	mon  *monitor
	obs  *observation
}

type eventKind int

const (
	headers eventKind = iota
	heartbeat
	content
	failed
)

type attemptEvent struct {
	index int
	kind  eventKind
	res   *http.Response
	err   error
}

// Only the selected stream reaches the progress tap and the tool decoder.
type contest struct {
	*parallelTransport
	ctx      context.Context
	events   chan attemptEvent
	cancel   [3]context.CancelFunc
	extras   []*os.File
	active   int
	tick     *time.Ticker
	fallback *http.Response
	selected io.ReadCloser
	beat     *bytes.Reader
}

func (t *parallelTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c := &contest{parallelTransport: t, ctx: req.Context(), events: make(chan attemptEvent), active: 1}
	limit := t.pool.limit()
	for c.active < limit && !t.pool.waiting() {
		f, err := t.pool.try()
		if err != nil || f == nil {
			break
		}
		c.extras = append(c.extras, f)
		c.active++
	}
	t.mon.Lock()
	t.obs.Parallel = c.active
	t.obs.Active = c.active
	t.mon.Unlock()
	if c.active == 1 {
		return t.base.RoundTrip(req)
	}
	req.Body.Close()
	c.tick = time.NewTicker(100 * time.Millisecond)
	for i := range c.active {
		ctx, cancel := context.WithCancel(req.Context())
		c.cancel[i] = cancel
		clone := req.Clone(ctx)
		clone.Body = io.NopCloser(bytes.NewReader(t.body))
		go c.probe(i, clone)
	}
	res, err := c.next(false)
	if err != nil {
		c.Close()
		return nil, err
	}
	if res != nil {
		// A non-SSE reply or a rejection before any stream started.
		c.selected = res.Body
		res.Body = responseBody{c.selected, c}
		return res, nil
	}
	// No upstream request ID is known to be the winner at this point.
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{
		"Content-Type": {"text/event-stream"}, "Cache-Control": {"no-cache"},
	}, ContentLength: -1, Request: req, Body: c}, nil
}

func (c *contest) probe(index int, req *http.Request) {
	res, err := c.base.RoundTrip(req)
	send := func(kind eventKind) bool {
		var reply *http.Response
		if kind == content || kind == failed {
			reply = res
		}
		select {
		case c.events <- attemptEvent{index, kind, reply, err}:
			return true
		case <-req.Context().Done():
			if res != nil {
				res.Body.Close()
			}
			return false
		}
	}
	if err != nil {
		send(failed)
		return
	}
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != 200 || typ != "text/event-stream" || (res.Header.Get("Content-Encoding") != "" && res.Header.Get("Content-Encoding") != "identity") {
		// An error body may itself stall. Keep it off the selection loop.
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, maxRepair+1))
		res.Body.Close()
		if readErr != nil || len(raw) > maxRepair {
			res = nil
			err = io.ErrUnexpectedEOF
		} else {
			res.Body = io.NopCloser(bytes.NewReader(raw))
		}
		send(failed)
		return
	}
	if !send(headers) {
		return
	}
	reader := bufio.NewReader(res.Body)
	var pending bytes.Buffer
	var frame int
	check := tap{obs: c.obs}
	continued := false
	for {
		line, readErr := reader.ReadSlice('\n')
		pending.Write(line)
		if pending.Len() > maxRepair {
			err = io.ErrUnexpectedEOF
			break
		}
		if readErr == bufio.ErrBufferFull {
			continued = true
			continue
		}
		if readErr != nil {
			err = io.ErrUnexpectedEOF
			break
		}
		if continued || (!bytes.Equal(line, []byte("\n")) && !bytes.Equal(line, []byte("\r\n"))) {
			continued = false
			continue
		}
		data := eventData(pending.Bytes()[frame:])
		m := parseObject(data)
		if len(data) == 0 || m["type"] == "ping" {
			pending.Truncate(frame)
			if !send(heartbeat) {
				return
			}
			continue
		}
		frame = pending.Len()
		if bytes.Equal(data, []byte("[DONE]")) {
			break
		}
		if m == nil || m["error"] != nil || m["type"] == "error" {
			break
		}
		check.measure(m)
		if len(check.parts) > 0 {
			res.Body = responseBody{io.MultiReader(&pending, reader), res.Body}
			send(content)
			return
		}
		if check.current.Finished {
			break
		}
	}
	res.Body.Close()
	res.Body = io.NopCloser(&pending)
	send(failed)
}

func (c *contest) drop(i int) {
	c.cancel[i]()
	c.cancel[i] = nil
	c.active--
	if n := len(c.extras); n > 0 {
		c.extras[n-1].Close()
		c.extras = c.extras[:n-1]
	}
}

func (c *contest) Close() error {
	c.tick.Stop()
	if c.selected != nil {
		c.selected.Close()
	}
	if c.fallback != nil {
		c.fallback.Body.Close()
	}
	for i, cancel := range c.cancel {
		if cancel != nil {
			c.drop(i)
		}
	}
	return nil
}

// next returns the initial SSE headers or one keepalive before selection.
// A different primary can reclaim a redundant copy while all three slots are busy.
func (c *contest) next(streaming bool) (*http.Response, error) {
	for {
		select {
		case <-c.ctx.Done():
			return nil, c.ctx.Err()
		case <-c.tick.C:
			if c.active > 1 && c.pool.waiting() {
				for i := len(c.cancel) - 1; i >= 0; i-- {
					if c.cancel[i] != nil {
						c.drop(i)
						break
					}
				}
				c.mon.Lock()
				c.obs.Active = c.active
				c.obs.Yielded++
				c.mon.Unlock()
			}
		case e := <-c.events:
			if c.cancel[e.index] == nil {
				if e.res != nil {
					e.res.Body.Close()
				}
				continue
			}
			switch e.kind {
			case headers:
				if !streaming {
					if c.fallback != nil {
						c.fallback.Body.Close()
						c.fallback = nil
					}
					return nil, nil
				}
			case heartbeat:
				if streaming {
					return nil, nil
				}
			case content:
				for i, cancel := range c.cancel {
					if cancel != nil && i != e.index {
						c.drop(i)
					}
				}
				c.tick.Stop()
				c.mon.Lock()
				c.obs.Winner = e.index + 1
				c.obs.Active = 1
				c.mon.Unlock()
				return e.res, nil
			case failed:
				// Preserve an upstream error for the client only if every attempt fails.
				if e.res != nil {
					typ, _, _ := mime.ParseMediaType(e.res.Header.Get("Content-Type"))
					usable := e.err == nil && (!streaming || typ == "text/event-stream" && e.res.StatusCode == 200)
					if usable && (c.fallback == nil || e.res.StatusCode == 200) {
						if c.fallback != nil {
							c.fallback.Body.Close()
						}
						c.fallback = e.res
					} else {
						e.res.Body.Close()
					}
				}
				c.drop(e.index)
				c.mon.Lock()
				c.obs.Active = c.active
				if e.res != nil && e.res.StatusCode == 429 {
					c.obs.Rejected++
				}
				c.mon.Unlock()
				if c.active == 0 {
					r := c.fallback
					c.fallback = nil
					if r != nil {
						return r, nil
					}
					return nil, io.ErrUnexpectedEOF
				}
			}
		}
	}
}

func (c *contest) Read(p []byte) (int, error) {
	if c.selected != nil {
		return c.selected.Read(p)
	}
	if c.beat != nil && c.beat.Len() > 0 {
		return c.beat.Read(p)
	}
	res, err := c.next(true)
	if err != nil {
		return 0, err
	}
	if res == nil {
		c.beat = bytes.NewReader([]byte(": keepalive\n\n"))
		return c.beat.Read(p)
	}
	c.selected = res.Body
	return c.selected.Read(p)
}
