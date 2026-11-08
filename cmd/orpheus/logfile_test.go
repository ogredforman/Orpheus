package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCappedFileRotates(t *testing.T) {
	dir := t.TempDir()
	c, err := openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.max = 100
	line := bytes.Repeat([]byte("x"), 39)
	line = append(line, '\n') // 40 bytes
	for range 3 {             // the third would pass 100: rotates first
		if _, err := c.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	size := func(name string) int64 {
		t.Helper()
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, want 0600", name, st.Mode().Perm())
		}
		return st.Size()
	}
	if got := size("orpheus.log.1"); got != 80 {
		t.Errorf("orpheus.log.1 = %d bytes, want 80", got)
	}
	if got := size("orpheus.log"); got != 40 {
		t.Errorf("orpheus.log = %d bytes, want 40", got)
	}

	// Reopening appends and counts what is already there.
	_ = c.Close()
	c, err = openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.size != 40 {
		t.Errorf("reopened size = %d, want 40", c.size)
	}
	_ = c.Close()
}

func TestCappedFileReopensAfterFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.max = 10
	line := []byte("0123456789\n")
	if _, err := c.Write(line); err != nil {
		t.Fatal(err)
	}
	_ = c.f.Close() // let Windows remove the dir
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(line); err == nil { // rotation's reopen fails: no dir
		t.Fatal("write with the dir gone: want an error")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(line); err != nil {
		t.Fatalf("write after the dir came back: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(line); !errors.Is(err, os.ErrClosed) {
		t.Errorf("write after Close = %v, want os.ErrClosed", err)
	}
}
