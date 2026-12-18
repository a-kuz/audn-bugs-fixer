//go:build !windows

package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
)

func client(l *net.TCPListener, addr, mode, hintFile string) int {
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return 1
	}
	watch, err := startWatcher(l, exe, []string{"-worker", "-mode", mode, "-vision-file", hintFile})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer watch.close()
	args := flag.Args()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "ANTHROPIC_BASE_URL="+addr)
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGHUP, os.Interrupt)
	defer signal.Stop(ch)
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case sig := <-ch:
			_ = cmd.Process.Signal(sig)
		case err := <-done:
			if err != nil {
				if status, ok := err.(*exec.ExitError); ok {
					return status.ExitCode()
				}
				return 1
			}
			return 0
		}
	}
}

func standalone(s *http.Server, l net.Listener, addr string, headless bool) int {
	fmt.Fprintln(os.Stderr, "AUDN Bugs Fixer", addr)
	return serveHTTP(s, l)
}

func showError(err error)         { fmt.Fprintln(os.Stderr, err) }
func restoreWindow(port int) bool { return false }

func platformLauncher() launcher {
	return launcher{worker: flag.Bool("worker", false, "serve the inherited listener"), serve: serveWorker, client: client}
}
