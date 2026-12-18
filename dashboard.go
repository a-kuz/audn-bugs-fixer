package main

import (
	"embed"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

//go:embed dashboard/index.html dashboard/style.css dashboard/app.js dashboard/live.js dashboard/icon.svg NOTICES.txt
var assets embed.FS

func (pool slots) setLimit(limit byte) error {
	dir := string(pool)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "limit-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write([]byte{limit})
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "limit"))
}

func dashboard(mon *monitor, mode string, pool slots, requests, changed *atomic.Uint64) func(http.ResponseWriter, *http.Request) bool {
	files := map[string]string{"/": "text/html", "/app.js": "text/javascript", "/live.js": "text/javascript", "/style.css": "text/css", "/icon.svg": "image/svg+xml", "/NOTICES.txt": "text/plain"}
	return func(w http.ResponseWriter, r *http.Request) bool {
		path := r.URL.Path
		mime, asset := files[path]
		if !asset && path != "/api/session" && path != "/api/live" && path != "/api/parallel" {
			return false
		}
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		site, origin := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
		if !ok || r.Host != local.String() || r.URL.IsAbs() || r.URL.RawPath != "" ||
			(origin != "" || r.Method == "PUT") && origin != "http://"+r.Host ||
			site != "" && site != "none" && site != "same-origin" ||
			!asset && r.Header.Get("X-Warlock") != "dashboard" {
			http.Error(w, "local dashboard only", 403)
			return true
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
		if path == "/api/parallel" && r.Method == "PUT" {
			b, err := io.ReadAll(io.LimitReader(r.Body, 2))
			if err != nil || r.Header.Get("Content-Type") != "application/json" || len(b) != 1 || b[0] < '1' || b[0] > '3' {
				http.Error(w, "use 1, 2 or 3", 400)
				return true
			}
			if pool == "" || pool.setLimit(b[0]) != nil {
				http.Error(w, "cannot save", 503)
				return true
			}
		} else if r.Method != "GET" {
			http.Error(w, "unsupported method", 405)
			return true
		}
		if asset {
			if path == "/" {
				path = "/index.html"
			}
			file := "dashboard" + path
			if path == "/NOTICES.txt" {
				file = strings.TrimPrefix(path, "/")
			}
			b, err := assets.ReadFile(file)
			if err != nil {
				http.NotFound(w, r)
				return true
			}
			w.Header().Set("Content-Type", mime+"; charset=utf-8")
			w.Write(b)
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		switch path {
		case "/api/session":
			json.NewEncoder(w).Encode(object{"mode": mode, "requests": requests.Load(), "changed": changed.Load(), "rows": mon.snapshot()})
		case "/api/live":
			mon.liveResponse(w, r)
		case "/api/parallel":
			limit := 1
			if pool != "" {
				limit = pool.limit()
			}
			io.WriteString(w, strconv.Itoa(limit))
		}
		return true
	}
}
