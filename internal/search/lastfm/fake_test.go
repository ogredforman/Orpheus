package lastfm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFakeListeners(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "lastfm"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"daft-punk-harder-better-faster-stronger.json": `{"track":{"listeners":"2150000","artist":{"name":"Daft Punk"}}}`,
		"daft-punk-one-more-time.json":                 `{"track":{"listeners":"98000"}}`,
		"stairway-to-heaven-stairway-to-heaven.json":   `{"track":{"listeners":"1488762","artist":{"name":"Led Zeppelin"}}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "lastfm", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &Fake{Dir: dir}
	tests := []struct {
		artist, title string
		want          int64
	}{
		{"Daft Punk", "Harder, Better, Faster, Stronger", 2150000},
		{"Daft Punk", "One More Time", 98000},           // no artist in the body
		{"Stairway to Heaven", "Stairway to Heaven", 0}, // autocorrected to another artist
		{"Nobody", "Unknown Song", 0},
	}
	for _, tt := range tests {
		got, err := f.Listeners(context.Background(), tt.artist, tt.title)
		if err != nil || got != tt.want {
			t.Errorf("Listeners(%q, %q) = %d, %v; want %d", tt.artist, tt.title, got, err, tt.want)
		}
	}
}

func TestFakeListenersError(t *testing.T) {
	boom := errors.New("lastfm down")
	f := &Fake{Dir: "../../../testdata/search/fixtures", Err: boom}
	if _, err := f.Listeners(context.Background(), "Daft Punk", "Harder, Better, Faster, Stronger"); err != boom {
		t.Errorf("err = %v, want injected", err)
	}
}

func TestFakeListenersNotFoundBody(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "lastfm"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"error":6,"message":"Track not found"}`)
	if err := os.WriteFile(filepath.Join(dir, "lastfm", "a-b.json"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := (&Fake{Dir: dir}).Listeners(context.Background(), "a", "b"); n != 0 || err != nil {
		t.Errorf("not-found body = %d, %v; want 0, nil", n, err)
	}
}
