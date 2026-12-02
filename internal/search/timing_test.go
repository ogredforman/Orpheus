package search_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestSearchLogsStepTimings(t *testing.T) {
	var buf bytes.Buffer
	s := newSearcher(sharedFixtures, nil, nil)
	s.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tr, _, err := s.Search(context.Background(), "daft punk harder better faster stronger")
	if err != nil || tr == nil {
		t.Fatalf("Search = %v, %v; want a confident track", tr, err)
	}
	for _, step := range []string{"deezer search", "artist top tracks", "lastfm listeners", "audio search songs", "stream url"} {
		if !strings.Contains(buf.String(), `msg="`+step+`" took=`) {
			t.Errorf("no Debug line for %q in:\n%s", step, buf.String())
		}
	}
}

func TestSearchLogsCatalogError(t *testing.T) {
	for _, tt := range []struct {
		name     string
		err      error
		wantWarn bool
	}{
		{"deezer error", errors.New("deezer down"), true},
		{"deezer miss", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			s := newSearcher(writeFixtures(t, map[string]string{}), tt.err, nil)
			s.Log = slog.New(slog.NewTextHandler(&buf, nil))
			if _, _, err := s.Search(context.Background(), "unknown thing"); err != nil {
				t.Fatalf("Search error = %v; want the fallback to run", err)
			}
			got := strings.Contains(buf.String(), `level=WARN msg="deezer search failed, falling back to youtube" query="unknown thing" err="deezer down"`)
			if got != tt.wantWarn || (!tt.wantWarn && strings.Contains(buf.String(), "level=WARN")) {
				t.Errorf("Warn logged = %v, want %v; log:\n%s", got, tt.wantWarn, buf.String())
			}
		})
	}
}
