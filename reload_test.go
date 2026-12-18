//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This test binary is also the two workers. Its executable name tells
// which generation served a connection.
func TestWorkerFixture(t *testing.T) {
	if len(os.Args) < 3 || os.Args[2] != "--" {
		t.SkipNow()
	}
	name, _ := os.Readlink(os.Args[0])
	os.Exit(serveWorker(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		fmt.Fprintln(w, filepath.Base(name))
		w.(http.Flusher).Flush()
		if r.URL.Path == "/open" {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		fmt.Fprintln(w, "end")
	})))
}

func TestHotUpdate(t *testing.T) {
	dir := t.TempDir()
	real, _ := os.Executable()
	for _, alias := range []string{"old", "new"} {
		// The file inode must change for the watcher.
		src, err := os.ReadFile(real)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, alias), src, 0700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "current")
	if err := os.Symlink(filepath.Join(dir, "old"), path); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	v, err := startWatcher(l.(*net.TCPListener), path, []string{"-test.run=^TestWorkerFixture$", "--"})
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	address := l.Addr().String()
	c, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	fmt.Fprintf(c, "POST /open HTTP/1.1\r\nHost: %s\r\nContent-Length: 524288\r\n\r\n", address)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := bufio.NewReader(resp.Body)
	if line, err := buf.ReadString('\n'); err != nil || line != "old\n" {
		t.Fatal(line, err)
	}
	if err = os.Symlink(filepath.Join(dir, "new"), path+".next"); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".next", path); err != nil {
		t.Fatal(err)
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Second}
	for start := time.Now(); ; {
		res, err := client.Get("http://" + address + "/")
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%v %q", time.Since(start), b)
		if string(b) == "new\nend\n" {
			break
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("did not switch")
		}
		time.Sleep(120 * time.Millisecond)
	}
	if _, err = io.WriteString(c, strings.Repeat("x", 524288)); err != nil {
		t.Fatal(err)
	}
	if line, err := buf.ReadString('\n'); line != "end\n" || err != nil {
		t.Fatal(line, err)
	}

	resp.Body.Close()
	c.Close()
	exitStart := time.Now()
	select {
	case <-v.initialExit:
		t.Logf("Drained in %s", time.Since(exitStart))
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("draining worker still listening")
	}
}
