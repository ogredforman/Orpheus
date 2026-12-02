package search_test

import (
	"context"
	"errors"
	"net/netip"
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
		LookupHost: publicHost, // URL tests never touch DNS
	}
}

func publicHost(context.Context, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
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
func (panicPopularity) TrackArtists(context.Context, string, int) ([]string, error) {
	panic("boom")
}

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
	// The studio "Apologize" has no audio; only a live concert recording with no variant word in
	// its title does (PLAN 3.22), which must not play. Its feat. single still may.
	liveAlbum := map[string]string{
		deezerFile("apologize onerepublic"): `{"data":[
			{"id":1,"title":"Apologize","duration":208,"rank":900000,"artist":{"name":"OneRepublic"},"album":{"title":"Dreaming Out Loud"}},
			{"id":2,"title":"Apologize (from One Night In Malibu)","duration":192,"rank":220057,"artist":{"name":"OneRepublic"},"album":{"title":"One Night In Malibu"}}]}`,
		songsFile("OneRepublic Apologize (from One Night In Malibu)"): `{"title":"Apologize (from One Night In Malibu)","uploader":"OneRepublic","duration":192,"webpage_url":"https://yt/ap-malibu"}`,
	}
	// The studio "Apologize" has no audio; another artist's plain "Apologize" does (PLAN 5.3). It
	// must not auto-play, only be offered as a choice.
	otherArtist := map[string]string{
		deezerFile("apologize onerepublic"): `{"data":[
			{"id":1,"title":"Apologize","duration":208,"rank":900000,"artist":{"name":"OneRepublic"}},
			{"id":5,"title":"Apologize","duration":200,"rank":100000,"artist":{"name":"Twinkle Twinkle Little Rock Star"}}]}`,
		songsFile("Twinkle Twinkle Little Rock Star Apologize"): `{"title":"Apologize","uploader":"Twinkle Twinkle Little Rock Star","duration":200,"webpage_url":"https://yt/ap-twinkle"}`,
	}
	featSingle := map[string]string{
		deezerFile("onerepublic apologize"): `{"data":[
			{"id":1,"title":"Apologize","duration":208,"rank":900000,"artist":{"name":"OneRepublic"}},
			{"id":3,"title":"Apologize (feat. Timbaland)","duration":184,"rank":500000,"artist":{"name":"OneRepublic"}}]}`,
		songsFile("OneRepublic Apologize (feat. Timbaland)"): `{"title":"Apologize (feat. Timbaland)","uploader":"OneRepublic","duration":184,"webpage_url":"https://yt/ap-feat"}`,
	}
	// The query asks for live: the first live version has no audio, so another live one plays.
	liveRetry := map[string]string{
		deezerFile("apologize live"): `{"data":[
			{"id":1,"title":"Apologize (Live)","duration":210,"rank":900000,"artist":{"name":"OneRepublic"}},
			{"id":4,"title":"Apologize (Live at Wembley)","duration":215,"rank":400000,"artist":{"name":"OneRepublic"}}]}`,
		songsFile("OneRepublic Apologize (Live at Wembley)"): `{"title":"Apologize (Live at Wembley)","uploader":"OneRepublic","duration":215,"webpage_url":"https://yt/ap-wembley"}`,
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
	// No catalog match; the artist's name holds "mix", so only the club mix is a variant.
	artistMix := map[string]string{
		videosFile("black magic"): `{"title":"Little Mix - Black Magic (Club Mix)","uploader":"Little Mix","duration":200,"webpage_url":"https://yt/bm-club"}
{"title":"Little Mix - Black Magic (Official Video)","uploader":"Little Mix","duration":200,"webpage_url":"https://yt/bm"}`,
		videosFile("little mix black magic"): `{"title":"Little Mix - Black Magic (Club Mix)","uploader":"Little Mix","duration":200,"webpage_url":"https://yt/bm-club"}
{"title":"Little Mix - Black Magic (Official Video)","uploader":"Little Mix","duration":200,"webpage_url":"https://yt/bm"}`,
	}
	leadLive := map[string]string{
		videosFile("song"): `{"title":"Song (Live) - Artist","uploader":"Artist","duration":200,"webpage_url":"https://yt/s-live"}
{"title":"Song - Artist","uploader":"Artist","duration":200,"webpage_url":"https://yt/s"}`,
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
		wantAudio   string   // played audio URL; "" when no track
		wantCatalog string   // played catalog id; "" for none
		wantAlts    int      // -1: at least one (shared recorded fixtures)
		wantChoices []string // choices, in order, when there is no track
		noAudio     bool     // choices because the confident pick had no audio (res stays Confident)
		wantErr     error
	}{
		{name: "confident, YouTube Music song", input: hbfs,
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001", wantCatalog: "3135556", wantAlts: -1},
		{name: "Last.fm fails, search succeeds", input: hbfs, pop: &lastfm.Fake{Err: errors.New("down")},
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001", wantCatalog: "3135556", wantAlts: -1},
		{name: "Last.fm panics, search succeeds", input: hbfs, pop: panicPopularity{},
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001", wantCatalog: "3135556", wantAlts: -1},
		{name: "URL", input: "  https://music.youtube.com/watch?v=hbfsSong001 ",
			wantAudio: "https://music.youtube.com/watch?v=hbfsSong001"},
		{name: "unknown URL", input: "https://example.com/nope", wantErr: search.ErrBadURL},
		{name: "YouTube fallback skips wrong length, remix song, and live video", files: videoFallback, input: "artist song a",
			wantAudio: "https://yt/a-video", wantCatalog: "7"},
		{name: "next candidate", files: retry, input: "artist song b",
			wantAudio: "https://yt/b2", wantCatalog: "2", wantAlts: 0},
		{name: "variant word in artist name", files: variantArtist, input: "live lightning crashes",
			wantAudio: "https://yt/lc", wantCatalog: "9"},
		{name: "never retries into a variant", files: noStudio, input: "artist song c",
			noAudio: true, wantChoices: []string{"Song C (Live)"}},
		{name: "never retries into an unnamed live recording", files: liveAlbum, input: "apologize onerepublic",
			noAudio: true, wantChoices: []string{"Apologize (from One Night In Malibu)"}},
		{name: "never retries into another artist's version", files: otherArtist, input: "apologize onerepublic",
			noAudio: true, wantChoices: []string{"Apologize"}},
		{name: "no candidate has audio", files: map[string]string{
			deezerFile("artist song z"): `{"data":[{"id":9,"title":"Song Z","duration":200,"rank":900000,"artist":{"name":"Artist"}}]}`,
		}, input: "artist song z", wantErr: search.ErrNoAudio},
		{name: "retries into a feat. version", files: featSingle, input: "onerepublic apologize",
			wantAudio: "https://yt/ap-feat", wantCatalog: "3", wantAlts: 0},
		{name: "retries into another live version", files: liveRetry, input: "apologize live",
			wantAudio: "https://yt/ap-wembley", wantCatalog: "4", wantAlts: 0},
		{name: "not confident shows choices", files: ambiguous, input: "artist song",
			wantChoices: []string{"Song D", "Song E"}},
		{name: "catalog miss ranks videos", files: catalogMiss, input: "unknown thing",
			wantChoices: []string{"https://yt/u", "https://yt/u-live"}},
		{name: "catalog error ranks videos", files: catalogMiss, input: "unknown thing", catalogErr: errors.New("deezer down"),
			wantChoices: []string{"https://yt/u", "https://yt/u-live"}},
		{name: "catalog miss, variant word in artist name", files: artistMix, input: "black magic",
			wantChoices: []string{"https://yt/bm", "https://yt/bm-club"}},
		{name: "catalog miss, query names that artist", files: artistMix, input: "little mix black magic",
			wantChoices: []string{"https://yt/bm", "https://yt/bm-club"}},
		{name: "catalog miss, variant before the dash", files: leadLive, input: "song",
			wantChoices: []string{"https://yt/s", "https://yt/s-live"}},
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
				if track != nil || res.Confident != tt.noAudio || res.Chosen != nil {
					t.Fatalf("got track %+v, confident %v; want choices (confident %v)", track, res.Confident, tt.noAudio)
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
			altsOK := len(track.Alternatives) == tt.wantAlts || (tt.wantAlts == -1 && len(track.Alternatives) > 0)
			if gotCatalog != tt.wantCatalog || !altsOK {
				t.Errorf("catalog = %q with %d alternatives, want %q with %d", gotCatalog, len(track.Alternatives), tt.wantCatalog, tt.wantAlts)
			}
		})
	}
}

// blockingPopularity never answers until its context is cancelled.
type blockingPopularity struct{ started chan struct{} }

func (b blockingPopularity) TrackArtists(context.Context, string, int) ([]string, error) {
	return nil, nil
}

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

// TestArtistExpansion covers SPEC §7.1 step 3: an original that Deezer's search leaves out is
// found in a likely artist's top tracks, gets a Last.fm lookup, and wins confidently.
func TestArtistExpansion(t *testing.T) {
	remixes := `{"data":[
		{"id":1,"title":"Mr. Brightside (Thin White Duke Remix)","duration":300,"rank":465000,"artist":{"name":"The Killers"}},
		{"id":2,"title":"Mr. Brightside","duration":220,"rank":360000,"artist":{"name":"Part Time Killer"}},
		{"id":3,"title":"Mr. Brightside (Live)","duration":230,"rank":340000,"artist":{"name":"The Killers"}}]}`
	adele := `{"data":[
		{"id":20,"title":"Rolling in the Deep","duration":228,"rank":440000,"artist":{"name":"Adele Pop Hits"}},
		{"id":21,"title":"Rolling in the Deep (Originally Performed By Adele)","duration":230,"rank":60000,"artist":{"name":"The Piano Man"}}]}`
	tests := []struct {
		name, query string
		files       map[string]string
		wantID      string
	}{
		{"artist with several versions", "mr brightside", map[string]string{
			deezerFile("mr brightside"):             remixes,
			"deezer/artist/the-killers.json":        `{"data":[{"id":10,"title":"Mr. Brightside","duration":222,"rank":711000,"artist":{"name":"The Killers"}},{"id":11,"title":"Human","duration":245,"rank":726000,"artist":{"name":"The Killers"}}]}`,
			"lastfm/the-killers-mr-brightside.json": `{"track":{"listeners":"2900000","artist":{"name":"The Killers"}}}`,
		}, "10"},
		{"artist named in the query", "rolling in the deep adele", map[string]string{
			deezerFile("rolling in the deep adele"): adele,
			"deezer/artist/adele.json":              `{"data":[{"id":30,"title":"Rolling in the Deep","duration":228,"rank":745000,"artist":{"name":"Adele"}}]}`,
			"lastfm/adele-rolling-in-the-deep.json": `{"track":{"listeners":"2100000","artist":{"name":"Adele"}}}`,
		}, "30"},
		{"Last.fm hint", "sweet child of mine", map[string]string{
			deezerFile("sweet child of mine"):             `{"data":[{"id":40,"title":"Sweet Child of Mine","duration":300,"rank":170000,"artist":{"name":"Gregorian"}}]}`,
			"lastfm/search/sweet-child-of-mine.json":      `{"results":{"trackmatches":{"track":[{"name":"Sweet Child of Mine","artist":"Guns N' Roses","listeners":"86877"}]}}}`,
			"deezer/artist/guns-n-roses.json":             `{"data":[{"id":41,"title":"Sweet Child O' Mine","duration":356,"rank":934000,"artist":{"name":"Guns N' Roses"}}]}`,
			"lastfm/guns-n-roses-sweet-child-o-mine.json": `{"track":{"listeners":"2500000","artist":{"name":"Guns N' Roses"}}}`,
			"lastfm/gregorian-sweet-child-of-mine.json":   `{"track":{"listeners":"5000","artist":{"name":"Gregorian"}}}`,
		}, "41"},
		{"second Last.fm hint", "apologize", map[string]string{
			deezerFile("apologize"):             `{"data":[{"id":50,"title":"APOLOGIZE","duration":190,"rank":330000,"artist":{"name":"Baby Keem"}}]}`,
			"lastfm/search/apologize.json":      `{"results":{"trackmatches":{"track":[{"name":"Apologize","artist":"Timbaland","listeners":"1114384"},{"name":"Apologize","artist":"OneRepublic","listeners":"1053201"}]}}}`,
			"deezer/artist/timbaland.json":      `{"data":[{"id":51,"title":"The Way I Are","duration":179,"rank":910000,"artist":{"name":"Timbaland"}}]}`,
			"deezer/artist/onerepublic.json":    `{"data":[{"id":52,"title":"Apologize","duration":208,"rank":800000,"artist":{"name":"OneRepublic"}}]}`,
			"lastfm/onerepublic-apologize.json": `{"track":{"listeners":"1053201","artist":{"name":"OneRepublic"}}}`,
			"lastfm/baby-keem-apologize.json":   `{"track":{"listeners":"214055","artist":{"name":"Baby Keem"}}}`,
		}, "52"},
		{"accented artist counted under the plain spelling", "it girl", map[string]string{
			deezerFile("it girl"):                    `{"data":[{"id":60,"title":"It Girl","duration":180,"rank":300000,"artist":{"name":"Aliyah's Interlude"}},{"id":61,"title":"It Girl","duration":192,"rank":300000,"artist":{"name":"Jason Derülo"}}]}`,
			"lastfm/aliyah-s-interlude-it-girl.json": `{"track":{"listeners":"200000","artist":{"name":"Aliyah's Interlude"}}}`,
			"lastfm/jason-derülo-it-girl.json":       `{"track":{"listeners":"14000","artist":{"name":"Jason Derülo"}}}`,
			"lastfm/jason-derulo-it-girl.json":       `{"track":{"listeners":"900000","artist":{"name":"Jason Derulo"}}}`,
		}, "61"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeFixtures(t, tt.files)
			s := &search.Searcher{
				Catalog: &deezer.Fake{Dir: dir}, Popularity: &lastfm.Fake{Dir: dir},
				Audio: &audio.FakeSearch{Dir: dir}, Clock: clock.NewFake(time.Unix(0, 0)),
			}
			res, err := s.Rank(context.Background(), tt.query)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Confident || res.Candidates[0].Track.ID != tt.wantID {
				t.Errorf("confident %v, best %+v; want %s", res.Confident, res.Candidates[0].Track, tt.wantID)
			}
		})
	}
}

// TestArtistExpansionFailureIsOptional: a failing catalog lookup for top tracks only means
// fewer candidates, never a failed search.
func TestArtistExpansionFailureIsOptional(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		deezerFile("song x artist"): `{"data":[{"id":1,"title":"Song X","duration":200,"rank":900000,"artist":{"name":"Artist"}}]}`,
	})
	s := &search.Searcher{
		Catalog: failingTop{&deezer.Fake{Dir: dir}}, Popularity: panicPopularity{},
		Audio: &audio.FakeSearch{Dir: dir}, Clock: clock.NewFake(time.Unix(0, 0)),
	}
	res, err := s.Rank(context.Background(), "song x artist")
	if err != nil || len(res.Candidates) != 1 {
		t.Fatalf("got %+v, %v; want the one search result", res, err)
	}
}

type failingTop struct{ *deezer.Fake }

func (failingTop) ArtistTop(context.Context, string, int) ([]search.CatalogTrack, error) {
	panic("boom")
}

// blockingTop is a Catalog whose ArtistTop never answers until its context is cancelled.
type blockingTop struct {
	*deezer.Fake
	started chan struct{}
}

func (b blockingTop) ArtistTop(ctx context.Context, _ string, _ int) ([]search.CatalogTrack, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestArtistExpansionTimeout: a stalled artist lookup is dropped after the expansion timeout and
// the search goes on with Deezer's results.
func TestArtistExpansionTimeout(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		deezerFile("song x artist"): `{"data":[{"id":1,"title":"Song X","duration":200,"rank":900000,"artist":{"name":"Artist"}}]}`,
	})
	clk := clock.NewFake(time.Time{})
	cat := blockingTop{&deezer.Fake{Dir: dir}, make(chan struct{}, 3)}
	s := &search.Searcher{Catalog: cat, Audio: &audio.FakeSearch{Dir: dir}, Clock: clk}
	done := make(chan search.SearchResult, 1)
	go func() {
		res, _ := s.Rank(context.Background(), "song x artist")
		done <- res
	}()
	<-cat.started // the timeout is scheduled before any lookup starts
	clk.Advance(time.Minute)
	select {
	case res := <-done:
		if len(res.Candidates) != 1 || res.Candidates[0].Track.ID != "1" {
			t.Errorf("candidates = %+v, want the search result", res.Candidates)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Rank did not return after the expansion timeout")
	}
}

// songsDown fails YouTube Music searches only.
type songsDown struct{ *audio.FakeSearch }

func (songsDown) SearchSongs(context.Context, string, int) ([]search.AudioRef, error) {
	return nil, errors.New("yt music down")
}

func TestFindAudioSongsFailureTriesVideos(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		videosFile("Artist Song A"): `{"title":"Artist - Song A (Official Video)","uploader":"Artist","duration":202,"webpage_url":"https://yt/a-video"}`,
	})
	s := newSearcher(dir, nil, nil)
	s.Audio = songsDown{&audio.FakeSearch{Dir: dir}}
	got, err := s.FindAudio(context.Background(), search.CatalogTrack{Artist: "Artist", Title: "Song A", Duration: 200 * time.Second})
	if err != nil || got.URL != "https://yt/a-video" {
		t.Fatalf("FindAudio = %v, %v; want the YouTube video", got.URL, err)
	}
}

// TestFindAudioExactMatchTolerance: an exact title + artist match may be up to 5 s off the
// catalog duration; anything else keeps the 3 s limit.
func TestFindAudioExactMatchTolerance(t *testing.T) {
	tests := []struct {
		name, song string
		wantFound  bool
	}{
		{"exact match 4 s off", `{"title":"Song A","uploader":"Artist","duration":204,"webpage_url":"https://yt/a"}`, true},
		{"exact match 6 s off", `{"title":"Song A","uploader":"Artist","duration":206,"webpage_url":"https://yt/a"}`, false},
		{"featured credit 4 s off", `{"title":"Song A (feat. Artist)","uploader":"Other","duration":204,"webpage_url":"https://yt/a"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeFixtures(t, map[string]string{songsFile("Artist Song A"): tt.song})
			got, err := newSearcher(dir, nil, nil).FindAudio(context.Background(), search.CatalogTrack{Artist: "Artist", Title: "Song A", Duration: 200 * time.Second})
			if found := err == nil && got.URL == "https://yt/a"; found != tt.wantFound {
				t.Errorf("FindAudio = %+v, %v; want found %v", got, err, tt.wantFound)
			}
		})
	}
}

// streams answers StreamURL with err, or else a URL derived from the link.
type streams struct {
	*audio.FakeSearch
	err error
}

func (s streams) StreamURL(_ context.Context, ref search.AudioRef) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return "direct:" + ref.URL, nil
}

func TestFindAudioAddsStreamURL(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		videosFile("Artist Song A"): `{"title":"Artist - Song A (Official Video)","uploader":"Artist","duration":202,"webpage_url":"https://yt/a-video"}`,
	})
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{{"found", nil, "direct:https://yt/a-video"}, {"failure still plays through yt-dlp", errors.New("refused"), ""}} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSearcher(dir, nil, nil)
			s.Audio = streams{&audio.FakeSearch{Dir: dir}, tt.err}
			got, err := s.FindAudio(context.Background(), search.CatalogTrack{Artist: "Artist", Title: "Song A", Duration: 200 * time.Second})
			if err != nil || got.URL != "https://yt/a-video" || got.Stream != tt.want {
				t.Errorf("FindAudio = %+v, %v; want stream %q", got, err, tt.want)
			}
		})
	}
}

func TestSearchExactPick(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		deezerFile("song"):         `{"data":[{"id":7,"title":"Song A","duration":200,"rank":5,"artist":{"name":"Artist"}}]}`,
		songsFile("Artist Song A"): `{"title":"Song A","uploader":"Artist","duration":200,"webpage_url":"https://yt/a"}`,
	})
	s := newSearcher(dir, nil, nil)
	got, _, err := s.Search(context.Background(), search.CatalogPrefix+"7")
	if err != nil || got == nil || got.Audio.URL != "https://yt/a" || got.Catalog == nil || got.Catalog.ID != "7" {
		t.Fatalf("Search(dz:7) = %+v, %v; want Song A with its catalog track", got, err)
	}
	if _, _, err := s.Search(context.Background(), search.CatalogPrefix+"404"); err == nil {
		t.Error("Search(dz:404) succeeded, want an error")
	}
}

func TestSuggest(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		deezerFile("song"): `{"data":[{"id":7,"title":"Song A","duration":200,"rank":5,"artist":{"name":"Artist"}}]}`,
	})
	s := newSearcher(dir, nil, nil)
	for _, tc := range []struct {
		query string
		want  int
	}{{"song", 1}, {"  ", 0}, {"https://youtu.be/x", 0}} {
		got, err := s.Suggest(context.Background(), tc.query)
		if err != nil || len(got) != tc.want {
			t.Errorf("Suggest(%q) = %d tracks, %v; want %d", tc.query, len(got), err, tc.want)
		}
	}
}

// TestSuggestLastfmTimeout: a stuck Last.fm still gets a ranked list (the clock passes both
// popularityTimeout and suggestBudget, so this covers the degraded ranking, not which cut-off
// fired), with the variant penalty applied (studio above its club mix, though Deezer lists it first).
func TestSuggestLastfmTimeout(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		deezerFile("cupids chokehold"): `{"data":[
			{"id":1,"title":"Cupid's Chokehold (Club Mix)","duration":200,"rank":900000,"artist":{"name":"Gym Class Heroes"}},
			{"id":2,"title":"Cupid's Chokehold","duration":240,"rank":500000,"artist":{"name":"Gym Class Heroes"}}]}`,
	})
	clk := clock.NewFake(time.Time{})
	pop := blockingPopularity{started: make(chan struct{}, 25)}
	s := newSearcher(dir, nil, pop)
	s.Clock = clk

	type result struct {
		tracks []search.CatalogTrack
		err    error
	}
	done := make(chan result, 1)
	go func() {
		tracks, err := s.Suggest(context.Background(), "cupids chokehold")
		done <- result{tracks, err}
	}()
	<-pop.started // the budget timer is scheduled before any lookup starts
	clk.Advance(time.Minute)
	select {
	case r := <-done:
		if r.err != nil || len(r.tracks) != 2 || r.tracks[0].ID != "2" {
			t.Fatalf("Suggest = %+v, %v; want the studio track (2) first", r.tracks, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Suggest did not return after its budget")
	}
}
