package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestLocalDashboard(t *testing.T) {
	pool := testPool(t, 1)
	dest, _ := url.Parse("http://127.0.0.1:1")
	srv := httptest.NewServer(slotHandler(dest, "all", "", pool))
	defer srv.Close()
	request := func(path, method, body, origin, source string, header bool, expect int) string {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if header {
			req.Header.Set("X-Warlock", "dashboard")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", source)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != expect {
			t.Fatalf("%s %s %d", method, path, res.StatusCode)
		}
		return string(data)
	}
	for _, route := range []string{"/", "/app.js", "/live.js", "/style.css", "/icon.svg", "/NOTICES.txt"} {
		if request(route, "GET", "", "", "same-origin", false, 200) == "" {
			t.Fatal(route)
		}
	}
	for _, route := range []string{"/api/live", "/api/session", "/api/parallel"} {
		request(route, "GET", "", "", "same-origin", false, 403)
		request(route, "GET", "", "", "cross-site", true, 403)
	}
	request("/api/live", "GET", "", "", "same-origin", true, 204)
	if state := request("/api/session", "GET", "", "", "same-origin", true, 200); !json.Valid([]byte(state)) || !strings.Contains(state, `"rows":[]`) {
		t.Fatal(state)
	}
	for _, origin := range []string{"", "https://example.org"} {
		request("/api/parallel", "PUT", "3", origin, "same-origin", true, 403)
	}
	for _, val := range []string{"", "0", "4", "11", "2.0"} {
		request("/api/parallel", "PUT", val, srv.URL, "same-origin", true, 400)
	}
	if pool.limit() != 1 {
		t.Fatal("unexpected copies")
	}
	for _, val := range []string{"3", "2", "1"} {
		request("/api/parallel", "PUT", val, srv.URL, "same-origin", true, 200)
		if request("/api/parallel", "GET", "", "", "same-origin", true, 200) != val {
			t.Fatal("limit not retained")
		}
	}
}
