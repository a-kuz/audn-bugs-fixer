package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"os"

	"os/signal"

	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const maxBody = 128 << 20

func apiPath(r *http.Request) (string, bool) {
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	if p != r.URL.Path {
		p = "/" + p
	}
	if r.Method == http.MethodPost {
		switch p {
		case "/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions":
			return p, true
		}
	}
	if r.Method == http.MethodGet && p == "/v1/models" {
		return p, true
	}
	return "", false
}

func handler(target *url.URL, mode, vision string) http.Handler {
	return slotHandler(target, mode, vision, "")
}

func slotHandler(target *url.URL, mode, vision string, pool slots) http.Handler {
	var requests, changed, blocks atomic.Uint64
	var mon monitor
	repair := os.Getenv("AUDN_DSML") != "off"
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableCompression = true
	transport.ResponseHeaderTimeout = 30 * time.Minute
	proxy := &httputil.ReverseProxy{
		Transport: transport, FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header.Del("Cookie")
			p.Out.Header.Del("Referer")
		},
		ErrorLog: log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				http.Error(w, "AUDN upstream unavailable", http.StatusBadGateway)
			}
		},
	}
	ui := dashboard(&mon, mode, pool, &requests, &changed)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ui(w, r) {
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "CLI only", 403)
			return
		}
		if r.Method == "GET" && (r.URL.Path == "/trace" || r.URL.Path == "/live") {
			local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
			if !ok || r.Host != local.String() || r.Header.Get("Sec-Fetch-Site") != "" {
				http.NotFound(w, r)
				return
			}
			if r.URL.Path == "/live" {
				mon.liveResponse(w, r)
			} else {
				mon.send(w)
			}
			return
		}
		if r.Method == "GET" && r.URL.Path == "/health" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"mode": mode, "requests": requests.Load(), "changed": changed.Load(), "blocks": blocks.Load()})
			return
		}
		path, ok := apiPath(r)
		if !ok || r.URL.RawPath != "" || r.URL.IsAbs() {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Api-Key") == "" && r.Header.Get("Authorization") == "" {
			http.Error(w, "client authorization required", 401)
			return
		}
		o := &observation{Start: time.Now().UnixMilli(), Path: path}
		var policy *toolPolicy
		generation := path == "/v1/messages" || path == "/v1/chat/completions"
		tools := repair && generation
		var payload []byte
		if r.Method == http.MethodPost && (mode != "off" || vision != "" || tools || generation && pool != "") {
			var reader io.Reader = http.MaxBytesReader(w, r.Body, maxBody)
			enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
			switch enc {
			case "gzip":
				gz, err := gzip.NewReader(reader)
				if err != nil {
					http.Error(w, "bad gzip", 400)
					return
				}
				defer gz.Close()
				reader = gz
			case "identity", "":
			default:
				http.Error(w, "use identity or gzip", 415)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(reader, maxBody+1))
			if err != nil {
				http.Error(w, "request body not readable", 400)
				return
			}
			if len(raw) > maxBody {
				http.Error(w, "request too large", 413)
				return
			}
			out, n, err := transform(raw, path == "/v1/chat/completions", mode)
			if err != nil {
				http.Error(w, "invalid JSON request", 400)
				return
			}
			if vision != "" && path != "/v1/chat/completions" {
				beforeVision := len(out)
				out, err = ensureHint(out, vision)
				o.Hint = len(out) != beforeVision
				if err != nil {
					http.Error(w, "invalid system prompt", 400)
					return
				}
			}
			if tools {
				policy = requestTools(raw, path == "/v1/chat/completions")
			}
			o.Replayed = n
			if results := o.measure(raw, out); len(results) > 0 {
				r = r.WithContext(httptrace.WithClientTrace(r.Context(), mon.onSent(o, results)))
			}
			if n > 0 {
				changed.Add(1)
				blocks.Add(uint64(n))
			}
			r.Body = io.NopCloser(bytes.NewReader(out))
			payload = out
			r.ContentLength = int64(len(out))
			r.TransferEncoding = nil
			for _, k := range []string{"Content-Encoding", "Content-Length", "Content-MD5", "Digest"} {
				r.Header.Del(k)
			}
		}
		requests.Add(1)
		r.URL.Path = path
		mon.start(o)
		writer := &timedWriter{w, &mon, o}
		defer writer.done()
		rp := *proxy
		if generation {
			if pool != "" {
				mon.Lock()
				o.Queued = true
				mon.Unlock()
				lease, err := pool.acquire(r.Context())
				if err != nil {
					if r.Context().Err() == nil {
						http.Error(writer, "AUDN slot unavailable", http.StatusServiceUnavailable)
					}
					return
				}
				defer lease.Close()
				mon.Lock()
				o.Queued = false
				o.Admitted = time.Now().UnixMilli()
				mon.Unlock()
				if o.raceable {
					rp.Transport = &parallelTransport{base: transport, pool: pool, body: payload, mon: &mon, obs: o}
				}
			}
			r.Header.Set("Accept-Encoding", "identity")
			rp.ModifyResponse = func(res *http.Response) error {
				mon.track(res, o)
				if policy == nil {
					return nil
				}
				return policy.modify(res, func(n int) {
					mapped := make([]object, 0, n)
					for _, call := range policy.recovered {
						mapped = append(mapped, call.tool())
					}
					converted := piece{Kind: "converted", Start: o.Start, Text: string(asJSON(mapped))}
					mon.Lock()
					o.Recovered = n
					if mon.live.current == o {
						mon.live.appendParts([]piece{converted})
					}
					mon.Unlock()
				})
			}
		}
		rp.ServeHTTP(writer, r)
	})
}

func serveHTTP(s *http.Server, l net.Listener) int {
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-interrupt.Done(); s.Close() }()
	if err := s.Serve(l); err != nil && err != http.ErrServerClosed {
		return 1
	}
	return 0
}

type launcher struct {
	worker *bool
	serve  func(http.Handler) int
	client func(*net.TCPListener, string, string, string) int
}

func run() int {
	launcher := platformLauncher()
	headless := flag.Bool("headless", false, "serve without the Windows app window")
	mode := flag.String("mode", "all", "all, turn (after the latest user prompt), or off")
	port := flag.Int("port", 18087, "loopback port (0 selects an unused port)")
	hintFile := flag.String("vision-file", "", "ensure this instruction is present on Warlock Messages requests")

	flag.Parse()
	vision := ""
	if *hintFile != "" {
		b, err := os.ReadFile(*hintFile)
		if err != nil {
			showError(fmt.Errorf("Cannot read vision file. %w", err))
			return 1
		}
		vision = strings.TrimSpace(string(b))
	}
	if (*mode != "all" && *mode != "turn" && *mode != "off") || *port < 0 || *port > 65535 {
		showError(fmt.Errorf("Invalid mode or port"))
		return 2
	}
	dest, _ := url.Parse("https://platform.audn.ai/api")
	if launcher.worker != nil && *launcher.worker {
		return launcher.serve(slotHandler(dest, *mode, vision, localSlots()))
	}
	if !*headless && flag.NArg() == 0 && restoreWindow(*port) {
		return 0
	}
	l, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(*port))
	if err != nil {
		showError(fmt.Errorf("Cannot start the local proxy on port %d. %w", *port, err))
		return 1
	}
	defer l.Close()
	s := &http.Server{Handler: slotHandler(dest, *mode, vision, localSlots()), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: log.New(io.Discard, "", 0)}
	addr := "http://" + l.Addr().String()
	if flag.NArg() == 0 {
		return standalone(s, l, addr, *headless)
	}
	if launcher.client == nil {
		showError(fmt.Errorf("Use the connection settings in the app to configure your client"))
		return 2
	}
	return launcher.client(l.(*net.TCPListener), addr, *mode, *hintFile)
}
func main() { os.Exit(run()) }
