package search_test

import (
	"bytes"
	"context"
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
