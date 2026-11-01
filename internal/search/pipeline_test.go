package search_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
)

const sharedFixtures = "../../testdata/search/fixtures"

func deezerFile(q string) string { return "deezer/" + search.FixtureKey(q) + ".json" }
func songsFile(q string) string  { return "ytdlp/songs/" + search.FixtureKey(q) + ".jsonl" }
func videosFile(q string) string { return "ytdlp/videos/" + search.FixtureKey(q) + ".jsonl" }

// writeFixtures writes files (path relative to the fixtures root → content) into a temp root.
func writeFixtures(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newSearcher(dir string, catalogErr error, pop search.Popularity) *search.Searcher {
	if pop == nil {
		pop = &lastfm.Fake{Dir: dir}
	}
	return &search.Searcher{
		Catalog:    &deezer.Fake{Dir: dir, Err: catalogErr},
		Popularity: pop,
		Audio:      &audio.FakeSearch{Dir: dir},
		Clock:      clock.NewFake(time.Time{}),
	}
}

// choiceKey names a choice: its audio URL for a catalog-miss choice, else its title.
func choiceKey(c search.Candidate) string {
	if c.Audio != nil {
		return c.Audio.URL
	}
	return c.Track.Title
}

// panicPopularity simulates a crashing optional service.
type panicPopularity struct{}

func (panicPopularity) Listeners(context.Context, string, string) (int64, error) { panic("boom") }

func TestSearch(t *testing.T) {
	const hbfs = "daft punk harder better faster stronger"
	// Song B has no audio; its remaster does (next-candidate retry).
	retry := map[string]string{
		deezerFile("artist song b"): `{"data":[
			{"id":1,"title":"Song B","duration":200,"rank":900000,"artist":{"name":"Artist"}},
			{"id":2,"title":"Song B - 2011 Remaster","duration":201,"rank":500000,"artist":{"name":"Artist"}}]}`,
		songsFile("Artist Song B - 2011 Remaster"): `{"title":"Song B - 2011 Remaster","uploader":"Artist","duration":201,"webpage_url":"https://yt/b2"}`,
	}
	// Song C has no audio; only its live version does, which must never be picked.
	noStudio := map[string]string{
		deezerFile("artist song c"): `{"data":[
			{"id":1,"title":"Song C","duration":200,"rank":900000,"artist":{"name":"Artist"}},
			{"id":2,"title":"Song C (Live)","duration":260,"rank":500000,"artist":{"name":"Artist"}}]}`,
		songsFile("Artist Song C (Live)"): `{"title":"Song C (Live)","uploader":"Artist","duration":260,"webpage_url":"https://yt/c-live"}`,
	}
	// YouTube Music has only a wrong-length match; YouTube has a live video first, then the studio one.
	videoFallback := map[string]string{
		deezerFile("artist song a"): `{"data":[{"id":7,"title":"Song A","duration":200,"rank":900000,"artist":{"name":"Artist"}}]}`,
		songsFile("Artist Song A"): `{"title":"Song A","uploader":"Artist","duration":215,"webpage_url":"https://yt/a-long"}
{"title":"Song A (Remix)","uploader":"Artist","duration":200,"webpage_url":"https://yt/a-remix"}`,
		videosFile("Artist Song A"): `{"title":"Artist - Song A (Live)","uploader":"Artist","duration":201,"webpage_url":"https://yt/a-live"}
{"title":"Artist - Song A (Official Video)","uploader":"Artist","duration":202,"webpage_url":"https://yt/a-video"}`,
	}
	// The artist's name holds a variant word; its studio video must still match.
	variantArtist := map[string]string{
		deezerFile("live lightning crashes"): `{"data":[{"id":9,"title":"Lightning Crashes","duration":325,"rank":800000,"artist":{"name":"Live"}}]}`,
		videosFile("Live Lightning Crashes"): `{"title":"Live - Lightning Crashes (Official Music Video)","uploader":"Live","duration":326,"webpage_url":"https://yt/lc"}`,
	}
	ambiguous := map[string]string{
		deezerFile("artist song"): `{"data":[
			{"id":1,"title":"Song D","duration":200,"rank":500000,"artist":{"name":"Artist"}},
			{"id":2,"title":"Song E","duration":200,"rank":500000,"artist":{"name":"Artist"}}]}`,
	}
	catalogMiss := map[string]string{
		videosFile("unknown thing"): `{"title":"Unknown Thing (Live)","uploader":"Someone","duration":300,"webpage_url":"https://yt/u-live"}
{"title":"Unknown Thing","uploader":"Someone","duration":200,"webpage_url":"https://yt/u"}`,
	}

	tests := []struct {
		name        string
		files       map[string]string // nil: the shared fixtures
		input       string
		catalogErr  error
		pop         search.Popularity
		wantAudio   string // played audio URL; "" when no track
		wantCatalog string // played catalog id; "" for none
		wantAlts    int
		wantChoices []string // choices, in order, when there is no track
		wantErr     error
	}{
		{name: "confident, YouTube Music song", input: hbfs,
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001", wantCatalog: "3135556", wantAlts: 1},
		{name: "Last.fm fails, search succeeds", input: hbfs, pop: &lastfm.Fake{Err: errors.New("down")},
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001", wantCatalog: "3135556", wantAlts: 1},
		{name: "Last.fm panics, search succeeds", input: hbfs, pop: panicPopularity{},
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001", wantCatalog: "3135556", wantAlts: 1},
		{name: "URL", input: "  https://music.youtube.com/watch?v=hbfsSong001 ",
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001"},
		{name: "unknown URL", input: "https://example.com/nope", wantErr: search.ErrBadURL},
		{name: "YouTube fallback skips wrong length, remix song, and live video", files: videoFallback, input: "artist song a",
			wantAudio: "https://yt/a-video", wantCatalog: "7"},
		{name: "next candidate", files: retry, input: "artist song b",
			wantAudio: "https://yt/b2", wantCatalog: "2", wantAlts: 0},
		{name: "variant word in artist name", files: variantArtist, input: "live lightning crashes",
			wantAudio: "https://yt/lc", wantCatalog: "9"},
		{name: "never retries into a variant", files: noStudio, input: "artist song c", wantErr: search.ErrNoAudio},
		{name: "not confident shows choices", files: ambiguous, input: "artist song",
			wantChoices: []string{"Song D", "Song E"}},
		{name: "catalog miss ranks videos", files: catalogMiss, input: "unknown thing",
			wantChoices: []string{"https://yt/u", "https://yt/u-live"}},
		{name: "catalog error ranks videos", files: catalogMiss, input: "unknown thing", catalogErr: errors.New("deezer down"),
			wantChoices: []string{"https://yt/u", "https://yt/u-live"}},
		{name: "catalog miss with no videos", files: map[string]string{}, input: "nothing at all", wantChoices: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := sharedFixtures
			if tt.files != nil {
				dir = writeFixtures(t, tt.files)
			}
			track, res, err := newSearcher(dir, tt.catalogErr, tt.pop).Search(context.Background(), tt.input)
			if tt.wantErr != nil || err != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if tt.wantChoices != nil {
				if track != nil || res.Confident || res.Chosen != nil {
					t.Fatalf("got track %+v, confident %v; want choices", track, res.Confident)
				}
				got := []string{}
				for _, c := range res.Candidates {
					got = append(got, choiceKey(c))
				}
				if !slices.Equal(got, tt.wantChoices) {
					t.Fatalf("choices = %q, want %q", got, tt.wantChoices)
				}
				return
			}
			if track == nil {
				t.Fatalf("no track; result %+v", res)
			}
			if track.Audio.URL != tt.wantAudio {
				t.Errorf("audio = %q, want %q", track.Audio.URL, tt.wantAudio)
			}
			gotCatalog := ""
			if track.Catalog != nil {
				gotCatalog = track.Catalog.ID
			}
			if res.Chosen != nil && res.Chosen.Track.ID != gotCatalog {
				t.Errorf("Chosen = %q, but playing %q", res.Chosen.Track.ID, gotCatalog)
			}
			if gotCatalog != tt.wantCatalog || len(track.Alternatives) != tt.wantAlts {
				t.Errorf("catalog = %q with %d alternatives, want %q with %d", gotCatalog, len(track.Alternatives), tt.wantCatalog, tt.wantAlts)
			}
		})
	}
}

// blockingPopularity never answers until its context is cancelled.
type blockingPopularity struct{ started chan struct{} }

func (b blockingPopularity) Listeners(ctx context.Context, _, _ string) (int64, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestSearchLastfmTimeout(t *testing.T) {
	clk := clock.NewFake(time.Time{})
	pop := blockingPopularity{started: make(chan struct{}, 25)}
	s := newSearcher(sharedFixtures, nil, pop)
	s.Clock = clk

	type result struct {
		track *search.Track
		err   error
	}
	done := make(chan result, 1)
	go func() {
		track, _, err := s.Search(context.Background(), "daft punk harder better faster stronger")
		done <- result{track, err}
	}()
	<-pop.started // the timeout is scheduled before any lookup starts
	clk.Advance(time.Minute)
	select {
	case r := <-done:
		if r.err != nil || r.track == nil {
			t.Fatalf("Search = %+v, %v; want a track", r.track, r.err)
		}
		if r.track.Catalog.ID != "3135556" {
			t.Errorf("catalog id = %q, want 3135556", r.track.Catalog.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Search did not return after the Last.fm timeout")
	}
}
