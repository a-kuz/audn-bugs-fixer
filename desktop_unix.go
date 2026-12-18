//go:build !windows && (!darwin || !cgo)

package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func standalone(s *http.Server, l net.Listener, addr string, headless bool) int {
	fmt.Fprintln(os.Stderr, "AUDN Bugs Fixer", addr)
	return serveHTTP(s, l)
}

func showError(err error)         { fmt.Fprintln(os.Stderr, err) }
func restoreWindow(port int) bool { return false }
