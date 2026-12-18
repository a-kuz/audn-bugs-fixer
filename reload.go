//go:build !windows

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// The launcher retains the listening socket. A new worker starts accepting
// before its predecessor drains in-flight streams on the same address.
func serveWorker(h http.Handler) int {
	sock := os.NewFile(3, "listener")
	ready := os.NewFile(4, "ready")
	l, err := net.FileListener(sock)
	sock.Close()
	if err != nil {
		return 1
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	finished := make(chan error, 1)
	go func() { finished <- s.Serve(l) }()
	if _, err = ready.Write([]byte{1}); err != nil {
		return 1
	}
	ready.Close()
	control := make(chan byte, 1)
	go func() {
		var command [1]byte
		_, _ = os.Stdin.Read(command[:])
		control <- command[0]
	}()
	select {
	case <-finished:
		return 1
	case cmd := <-control:
		if cmd == 'd' {
			_ = s.Shutdown(context.Background())
		} else {
			_ = s.Close()
		}
		return 0
	}
}

type worker struct {
	control io.WriteCloser
	exited  chan struct{}
}
type watcher struct {
	listener    *net.TCPListener
	path        string
	args        []string
	stop, done  chan struct{}
	initialExit <-chan struct{}
}

func (v *watcher) spawn() (*worker, error) {
	// TCPListener.File().Fd() may put the shared listener in blocking
	// mode, leaving Accept stuck in the draining worker.
	raw, err := v.listener.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var dupErr error
	err = raw.Control(func(f uintptr) {
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
		fd, dupErr = syscall.Dup(int(f))
		if dupErr == nil {
			syscall.CloseOnExec(fd)
		}
	})
	if dupErr != nil {
		return nil, dupErr
	}
	if err != nil {
		return nil, err
	}
	sock := os.NewFile(uintptr(fd), "listener")
	defer sock.Close()
	wait, ready, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer wait.Close()
	defer ready.Close()
	c := exec.Command(v.path, v.args...)
	c.ExtraFiles = []*os.File{sock, ready}
	c.Stderr = os.Stderr
	c.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "AUDN_DSML=" + os.Getenv("AUDN_DSML")}
	in, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err = c.Start(); err != nil {
		in.Close()
		return nil, err
	}
	ready.Close()
	w := &worker{in, make(chan struct{})}
	go func() { _ = c.Wait(); close(w.exited) }()
	_ = wait.SetReadDeadline(time.Now().Add(2 * time.Second))
	var b [1]byte
	if _, err = io.ReadFull(wait, b[:]); err != nil || b[0] != 1 {
		_ = in.Close()
		_ = c.Process.Kill()
		return nil, fmt.Errorf("proxy worker failed to start")
	}
	return w, nil
}
func startWatcher(l *net.TCPListener, path string, args []string) (*watcher, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	v := &watcher{listener: l, path: path, args: args, stop: make(chan struct{}), done: make(chan struct{})}
	w, err := v.spawn()
	if err != nil {
		return nil, err
	}
	v.initialExit = w.exited
	go func() {
		defer close(v.done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		defer func() { _ = w.control.Close(); <-w.exited }()
		for {
			select {
			case <-v.stop:
				return
			case <-ticker.C:
				next, err := os.Stat(path)
				if err != nil {
					continue
				}
				if os.SameFile(info, next) {
					select {
					case <-w.exited:
					default:
						continue
					}
				}
				fresh, err := v.spawn()
				if err != nil {
					continue
				}
				_, _ = w.control.Write([]byte{'d'})
				_ = w.control.Close()
				w, info = fresh, next
			}
		}
	}()
	return v, nil
}
func (v *watcher) close() { close(v.stop); <-v.done }
