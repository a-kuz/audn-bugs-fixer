package main

import (
	"context"

	"os"
	"path/filepath"
	"strconv"
	"strings"

	"time"
)

// Local instances share three advisory locks. Closing
// the descriptor releases the reservation even if the worker exits.
type slots string

func localSlots() slots {
	home, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return slots(filepath.Join(home, "audn-bugs-fixer", "slots"))
}

func (s slots) limit() int {
	b, err := os.ReadFile(filepath.Join(string(s), "limit"))
	if err != nil {
		return 1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 1 || n > 3 {
		return 1
	}
	return n
}

func (s slots) lock(name string, exclusive bool) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(string(s), name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	ok, err := reserve(f, exclusive)
	if !ok || err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (s slots) try() (*os.File, error) {
	for i := range 3 {
		f, err := s.lock(strconv.Itoa(i), true)
		if f != nil || err != nil {
			return f, err
		}
	}
	return nil, nil
}

func (s slots) waiting() bool {
	f, err := s.lock("waiting", true)
	if err != nil || f == nil {
		return true
	}
	f.Close()
	return false
}

func (s slots) acquire(ctx context.Context) (*os.File, error) {
	if err := os.MkdirAll(string(s), 0700); err != nil {
		return nil, err
	}
	f, err := s.try()
	if f != nil || err != nil {
		return f, err
	}
	wait, err := s.lock("waiting", false)
	if err != nil {
		return nil, err
	}
	defer wait.Close()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
			f, err := s.try()
			if f != nil || err != nil {
				return f, err
			}
		}
	}
}
