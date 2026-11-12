package search_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
	"github.com/ogredforman/Orpheus/internal/youtube"
)

var record = flag.Bool("record", false, "fetch live Deezer responses for the golden queries into the fixtures before checking accuracy (SPEC §10.4)")

type goldenSet struct {
	Baseline float64 `json:"baseline"` // minimum first-pick accuracy; only ever raised (SPEC §12)
	Queries  []struct {
		Query  string `json:"query"`
		Artist string `json:"artist"`
		Title  string `json:"title"`
		Kind   string `json:"kind"`
		Audio  bool   `json:"audio,omitempty"` // also check FindAudio finds the pick's audio (recorded YouTube fixtures)
	} `json:"queries"`
}

// TestGolden reports first-pick accuracy over the golden queries that have fixtures (SPEC §12).
// A first pick is the catalog decision /play would act on: a confident result whose best track
// matches the expected artist and title. A non-confident result (choices shown) counts as a miss.
// For queries marked audio, a hit must also find audio by the expected artist; failing that is an
// error, not a miss.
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
	s := &search.Searcher{
		Catalog:    &deezer.Fake{Dir: sharedFixtures},
		Popularity: &lastfm.Fake{Dir: sharedFixtures},
		Audio:      &audio.FakeSearch{Dir: sharedFixtures},
		Clock:      clock.NewFake(time.Unix(0, 0)),
	}
	if *record {
		for _, q := range g.Queries {
			recordDeezer(t, q.Query)
			time.Sleep(150 * time.Millisecond) // stays under Deezer's ~50 requests per 5 s
		}
		if key := os.Getenv("ORPHEUS_LASTFM_KEY"); key != "" {
			// Rank asks Last.fm for exactly the candidates the pipeline would look up.
			rec := &search.Searcher{Catalog: &deezerRecorder{Fake: s.Catalog.(*deezer.Fake)}, Popularity: &lastfmRecorder{key: key}, Clock: s.Clock}
			for _, q := range g.Queries {
				if _, err := rec.Rank(context.Background(), q.Query); err != nil {
					t.Fatalf("record lastfm %q: %v", q.Query, err)
				}
			}
			// FindAudio on the pick makes exactly the YouTube searches /play would make.
			rec = &search.Searcher{Catalog: s.Catalog, Popularity: s.Popularity, Audio: &audioRecorder{}, Clock: s.Clock}
			for _, q := range g.Queries {
				if !q.Audio {
					continue
				}
				res, err := rec.Rank(context.Background(), q.Query)
				if err != nil || !res.Confident {
					t.Fatalf("record audio %q: no confident pick (%v)", q.Query, err)
				}
				if _, err := rec.FindAudio(context.Background(), res.Chosen.Track); err != nil && !errors.Is(err, search.ErrNoAudio) {
					t.Fatalf("record audio %q: %v", q.Query, err)
				}
			}
		} else {
			t.Fatal("-record needs ORPHEUS_LASTFM_KEY: Last.fm decides which artists' top tracks are recorded")
		}
	}

	var ran, hit, skipped int
	for _, q := range g.Queries {
		if _, err := os.Stat(filepath.Join(sharedFixtures, "deezer", search.FixtureKey(q.Query)+".json")); err != nil {
			skipped++
			continue
		}
		ran++
		res, err := s.Rank(context.Background(), q.Query)
		switch {
		case err != nil:
			t.Logf("miss %q: error %v", q.Query, err)
		case !res.Confident:
			t.Logf("miss %q: not confident, want %s - %s%s", q.Query, q.Artist, q.Title, top(res))
		case !sameSong(res.Candidates[0].Track, q.Artist, q.Title):
			t.Logf("miss %q: want %s - %s%s", q.Query, q.Artist, q.Title, top(res))
		default:
			hit++
			if q.Audio {
				ref, err := s.FindAudio(context.Background(), res.Candidates[0].Track)
				if err != nil || !search.SameArtist(ref.Uploader, q.Artist) {
					t.Errorf("audio %q: got %q by %q (%v), want audio by %s", q.Query, ref.Title, ref.Uploader, err, q.Artist)
				}
			}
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

// sameText compares names the way search reads them, so "Edith Piaf" matches "Édith Piaf".
func sameText(a, b string) bool {
	return slices.Equal(search.Normalize(a).Tokens, search.Normalize(b).Tokens)
}

// sameSong reports whether t is the expected recording: the same artist and title, or the same
// song name with a qualifier that names no variant ("Hotel California (2013 Remaster)" and
// "Satisfaction (Mono)" are the studio recordings).
func sameSong(t search.CatalogTrack, artist, title string) bool {
	if !search.SameArtist(t.Artist, artist) {
		return false
	}
	if sameText(t.Title, title) {
		return true
	}
	base, qual := search.SplitTitle(t.Title)
	return sameText(base, title) && len(search.Normalize(qual).Variants) == 0
}

// top formats the best three candidates and their score parts, for tuning from the log.
func top(res search.SearchResult) string {
	var b strings.Builder
	for _, c := range res.Candidates[:min(3, len(res.Candidates))] {
		fmt.Fprintf(&b, "\n\t%.3f = text %.3f + pop %.3f (%d listeners, rank %d) - %.2f  %s - %s",
			c.TotalScore, c.TextScore, c.PopularityScore, c.Listeners, c.Track.Rank, c.VariantPenalty, c.Track.Artist, c.Track.Title)
	}
	return b.String()
}

// lastfmRecorder is a search.Popularity that calls live Last.fm and saves each response as the
// fixture lastfm.Fake reads (only with -record). track.search records recordHints results, more
// than the pipeline asks for, so changing its limit needs no re-record. Each call has its own transport, so it is safe
// for the pipeline's concurrent lookups.
type lastfmRecorder struct{ key string }

func (r *lastfmRecorder) Listeners(ctx context.Context, artist, title string) (int64, error) {
	ct := &captureTransport{}
	c := &lastfm.Client{HTTP: &http.Client{Transport: ct, Timeout: 10 * time.Second}, Key: r.key}
	n, err := c.Listeners(ctx, artist, title)
	if err != nil {
		return 0, err
	}
	return n, writeFixture("lastfm", artist+" "+title, ct.last)
}

func (r *lastfmRecorder) TrackArtists(ctx context.Context, query string, limit int) ([]string, error) {
	ct := &captureTransport{}
	c := &lastfm.Client{HTTP: &http.Client{Transport: ct, Timeout: 10 * time.Second}, Key: r.key}
	artists, err := c.TrackArtists(ctx, query, recordHints)
	if err != nil {
		return nil, err
	}
	return artists[:min(limit, len(artists))], writeFixture("lastfm/search", query, ct.last)
}

// deezerRecorder serves the recorded searches and fetches artist top tracks live, saving each
// as the fixture deezer.Fake reads (only with -record).
type deezerRecorder struct{ *deezer.Fake }

func (r *deezerRecorder) ArtistTop(ctx context.Context, artist string, limit int) ([]search.CatalogTrack, error) {
	ct := &captureTransport{}
	c := &deezer.Client{HTTP: &http.Client{Transport: ct, Timeout: 10 * time.Second}}
	tracks, err := c.ArtistTop(ctx, artist, limit)
	if err != nil {
		return nil, err
	}
	body := ct.last
	if len(tracks) == 0 { // no artist by that name: the last body is the artist search
		body = []byte(`{"data":[]}`)
	}
	return tracks, writeFixture("deezer/artist", artist, body)
}

// deezerTracks, lastfmInfo, and lastfmSearch are the parts of each response the fakes read.
type deezerTracks struct {
	Data []struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Duration int    `json:"duration"`
		Rank     int64  `json:"rank"`
		ISRC     string `json:"isrc,omitempty"`
		Artist   struct {
			Name string `json:"name"`
		} `json:"artist"`
		Album struct {
			Title       string `json:"title"`
			CoverMedium string `json:"cover_medium,omitempty"`
		} `json:"album"`
	} `json:"data"`
}

type lastfmInfo struct {
	Track struct {
		Listeners string `json:"listeners,omitempty"`
		Artist    struct {
			Name string `json:"name,omitempty"`
		} `json:"artist"`
	} `json:"track"`
}

type lastfmSearch struct {
	Results struct {
		Matches struct {
			Track []struct {
				Name      string `json:"name"`
				Artist    string `json:"artist"`
				Listeners string `json:"listeners"`
			} `json:"track"`
		} `json:"trackmatches"`
	} `json:"results"`
}

// fixtureShape returns a fresh value of the response shape stored in a fixture folder.
func fixtureShape(dir string) any {
	switch dir {
	case "lastfm":
		return &lastfmInfo{}
	case "lastfm/search":
		return &lastfmSearch{}
	default: // deezer, deezer/artist
		return &deezerTracks{}
	}
}

// writeFixture saves body, indented, as <sharedFixtures>/<dir>/<FixtureKey(name)>.json.
func writeFixture(dir, name string, body []byte) error {
	// Keep only the fields the fakes read: Deezer sends ~1 KB per track that search never uses.
	shape := fixtureShape(dir)
	if err := json.Unmarshal(body, shape); err != nil {
		return fmt.Errorf("fixture %s: %w", name, err)
	}
	b, err := json.MarshalIndent(shape, "", "  ")
	if err != nil {
		return fmt.Errorf("fixture %s: %w", name, err)
	}
	var out bytes.Buffer
	out.Write(b)
	out.WriteByte('\n')
	if err := os.MkdirAll(filepath.Join(sharedFixtures, dir), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sharedFixtures, dir, search.FixtureKey(name)+".json"), out.Bytes(), 0o644)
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

// audioRecorder is a search.AudioSearch over live InnerTube that saves each search's top
// recordAudio results in the yt-dlp shape audio.FakeSearch reads (only with -record). It records
// more than the pipeline asks for, so changing songsLimit or videosLimit needs no re-record.
type audioRecorder struct{ yt youtube.Client }

const (
	recordAudio = 5
	recordHints = 5
)

func (r *audioRecorder) SearchSongs(ctx context.Context, query string, limit int) ([]search.AudioRef, error) {
	return r.save("songs", query, limit)(r.yt.SearchSongs(ctx, query, recordAudio))
}

func (r *audioRecorder) SearchVideos(ctx context.Context, query string, limit int) ([]search.AudioRef, error) {
	return r.save("videos", query, limit)(r.yt.SearchVideos(ctx, query, recordAudio))
}

func (r *audioRecorder) StreamURL(context.Context, search.AudioRef) (string, error) { return "", nil }

func (r *audioRecorder) Resolve(context.Context, string) (search.AudioRef, error) {
	return search.AudioRef{}, search.ErrUnsupportedURL
}

// save returns a func that writes refs to ytdlp/<kind>/<key(query)>.jsonl and returns the first limit.
func (r *audioRecorder) save(kind, query string, limit int) func([]search.AudioRef, error) ([]search.AudioRef, error) {
	return func(refs []search.AudioRef, err error) ([]search.AudioRef, error) {
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		for _, ref := range refs {
			line := struct {
				URL      string  `json:"webpage_url"`
				Title    string  `json:"title"`
				Uploader string  `json:"uploader"`
				Duration float64 `json:"duration"`
			}{ref.URL, ref.Title, ref.Uploader, ref.Duration.Seconds()}
			if err := enc.Encode(line); err != nil {
				return nil, err
			}
		}
		dir := filepath.Join(sharedFixtures, "ytdlp", kind)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, search.FixtureKey(query)+".jsonl"), b.Bytes(), 0o644); err != nil {
			return nil, err
		}
		if limit > 0 && len(refs) > limit {
			refs = refs[:limit]
		}
		return refs, nil
	}
}

// recordDeezer saves the live Deezer /search response for query as its fixture (only with -record).
func recordDeezer(t *testing.T, query string) {
	t.Helper()
	ct := &captureTransport{}
	c := &deezer.Client{HTTP: &http.Client{Transport: ct, Timeout: 10 * time.Second}}
	if _, err := c.Search(context.Background(), query, search.CatalogLimit); err != nil {
		t.Fatalf("record %q: %v", query, err)
	}
	if err := writeFixture("deezer", query, ct.last); err != nil {
		t.Fatalf("record %q: %v", query, err)
	}
}

// TestSuggestMatchesPlay checks that autocomplete's top suggestion is the track a typed /play
// would pick, for every golden query /play is confident about (PLAN 3.6).
func TestSuggestMatchesPlay(t *testing.T) {
	data, err := os.ReadFile("../../testdata/search/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g goldenSet
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	s := &search.Searcher{
		Catalog:    &deezer.Fake{Dir: sharedFixtures},
		Popularity: &lastfm.Fake{Dir: sharedFixtures},
		Audio:      &audio.FakeSearch{Dir: sharedFixtures},
		Clock:      clock.NewFake(time.Unix(0, 0)),
	}
	checked := map[string]bool{}
	for _, q := range g.Queries {
		res, err := s.Rank(context.Background(), q.Query)
		if err != nil || !res.Confident {
			continue
		}
		got, err := s.Suggest(context.Background(), q.Query)
		if err != nil || len(got) == 0 || got[0].ID != res.Chosen.Track.ID {
			t.Errorf("Suggest(%q) top = %v, %v; /play picks %s - %s", q.Query, firstTrack(got), err, res.Chosen.Track.Artist, res.Chosen.Track.Title)
		}
		checked[q.Query] = true
	}
	for _, q := range []string{"ninja", "open arms", "bonfire", "cupids chokehold"} {
		if !checked[q] {
			t.Errorf("golden query %q was not compared (no fixture or not confident)", q)
		}
	}
}

func firstTrack(ts []search.CatalogTrack) string {
	if len(ts) == 0 {
		return "none"
	}
	return ts[0].Artist + " - " + ts[0].Title
}
