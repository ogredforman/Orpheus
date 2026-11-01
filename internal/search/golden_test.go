package search_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
)

var record = flag.Bool("record", false, "fetch live Deezer responses for the golden queries into the fixtures before checking accuracy (SPEC §10.4)")

type goldenSet struct {
	Baseline float64 `json:"baseline"` // minimum first-pick accuracy; only ever raised (SPEC §12)
	Queries  []struct {
		Query  string `json:"query"`
		Artist string `json:"artist"`
		Title  string `json:"title"`
		Kind   string `json:"kind"`
	} `json:"queries"`
}

// TestGolden reports first-pick accuracy over the golden queries that have fixtures (SPEC §12).
// A first pick is what /play would play: a confident result whose track matches the expected
// artist and title. A non-confident result (choices shown) counts as a miss.
func TestGolden(t *testing.T) {
	data, err := os.ReadFile("../../testdata/search/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g goldenSet
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	if g.Baseline <= 0 {
		t.Fatal("golden.json has no positive baseline")
	}
	if *record {
		// shortcut: no rate pacing, fine for ~50 queries; add a delay if the golden set nears Deezer's 50 requests per 5 s.
		for _, q := range g.Queries {
			recordDeezer(t, q.Query)
		}
	}
	s := &search.Searcher{
		Catalog:    &deezer.Fake{Dir: sharedFixtures},
		Popularity: &lastfm.Fake{Dir: sharedFixtures},
		Audio:      &audio.FakeSearch{Dir: sharedFixtures},
		Clock:      clock.NewFake(time.Unix(0, 0)),
	}

	var ran, hit, skipped int
	for _, q := range g.Queries {
		if _, err := os.Stat(filepath.Join(sharedFixtures, "deezer", search.FixtureKey(q.Query)+".json")); err != nil {
			skipped++
			continue
		}
		ran++
		track, _, err := s.Search(context.Background(), q.Query)
		switch {
		case err != nil:
			t.Logf("miss %q: error %v", q.Query, err)
		case track == nil:
			t.Logf("miss %q: not confident, want %s - %s", q.Query, q.Artist, q.Title)
		case !strings.EqualFold(track.Artist, q.Artist) || !strings.EqualFold(track.Title, q.Title):
			t.Logf("miss %q: got %s - %s, want %s - %s", q.Query, track.Artist, track.Title, q.Artist, q.Title)
		default:
			hit++
		}
	}
	if ran == 0 {
		t.Skipf("no golden query has fixtures (%d skipped)", skipped)
	}
	acc := float64(hit) / float64(ran)
	t.Logf("first-pick accuracy: %d/%d (%.0f%%), %d skipped (no fixtures)", hit, ran, acc*100, skipped)
	if acc < g.Baseline {
		t.Errorf("accuracy %.2f is below the baseline %.2f", acc, g.Baseline)
	}
}

// captureTransport keeps the last response body so -record can save it unchanged.
type captureTransport struct{ last []byte }

func (c *captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if c.last, err = io.ReadAll(resp.Body); err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(c.last))
	return resp, nil
}

// recordDeezer saves the live Deezer /search response for query as its fixture (only with -record).
func recordDeezer(t *testing.T, query string) {
	t.Helper()
	ct := &captureTransport{}
	c := &deezer.Client{HTTP: &http.Client{Transport: ct, Timeout: 10 * time.Second}}
	if _, err := c.Search(context.Background(), query, search.CatalogLimit); err != nil {
		t.Fatalf("record %q: %v", query, err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, ct.last, "", "  "); err != nil {
		t.Fatalf("record %q: %v", query, err)
	}
	out.WriteByte('\n')
	path := filepath.Join(sharedFixtures, "deezer", search.FixtureKey(query)+".json")
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
