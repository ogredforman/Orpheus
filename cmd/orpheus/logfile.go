package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// logMax is the size at which orpheus.log moves to orpheus.log.1 (replacing it) and starts over,
// so the two files never hold much more than 2×logMax.
const logMax = 5 << 20

// cappedFile is the log file in the data dir (ADR 0003): owner-only, rotated at max bytes.
type cappedFile struct {
	mu     sync.Mutex
	path   string
	max    int64
	f      *os.File
	size   int64
	closed bool
}

// openLog opens <dir>/orpheus.log for appending.
func openLog(dir string) (*cappedFile, error) {
	c := &cappedFile{path: filepath.Join(dir, "orpheus.log"), max: logMax}
	if err := c.open(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *cappedFile) open() error {
	f, err := os.OpenFile(c.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("open log file: %w", err)
	}
	c.f, c.size = f, st.Size()
	return nil
}

// Write appends p, first rotating when the file has reached max. slog writes one record per call.
func (c *cappedFile) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, os.ErrClosed
	}
	if c.f == nil { // an earlier reopen failed: try again so file logging comes back
		if err := c.open(); err != nil {
			return 0, err
		}
	}
	if c.size > 0 && c.size+int64(len(p)) > c.max {
		_ = c.f.Close()
		c.f = nil
		if err := os.Rename(c.path, c.path+".1"); err != nil {
			_ = os.Remove(c.path) // e.g. .1 held open on Windows: drop the old log rather than grow
		}
		if err := c.open(); err != nil {
			return 0, err
		}
	}
	n, err := c.f.Write(p)
	c.size += int64(n)
	return n, err
}

func (c *cappedFile) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.f == nil {
		return nil
	}
	err := c.f.Close()
	c.f = nil
	return err
}
