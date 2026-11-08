package main

import (
	"bytes"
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
