package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// User-facing search failures. Returned errors wrap these with the cause for logs, so callers
// match with errors.Is and show only the sentinel's message.
var (
	ErrNoAudio = errors.New("couldn't find audio for that song")
	ErrBadURL  = errors.New("couldn't play that link")
)

// CatalogPrefix marks /play input naming an exact catalog track ("dz:<Deezer id>"), as sent by
// autocomplete picks (SPEC §7.2 step 3).
const CatalogPrefix = "dz:"

const (
	catalogLimit      = 25                      // Deezer results per search (SPEC §7.1 step 3)
	popularityLimit   = 10                      // Last.fm lookups per search, best text scores first (step 5)
	popularityTimeout = 1500 * time.Millisecond // Last.fm is skipped for lookups slower than this
	// shortcut: InnerTube returns all songs in one request, but the yt-dlp fallback extracts each
	// (~2 s apiece, ~10 s for 5) when InnerTube fails; stream yt-dlp output and stop at the first
	// match if that slow path matters in real use.
	songsLimit     = 5               // YouTube Music "Songs" results checked (step 8.1); the right one can be #4 (PLAN 3.21)
	videosLimit    = 5               // regular YouTube results checked (step 8.3)
	audioTries     = 3               // candidates tried for audio before giving up (step 8.4)
	fallbackLimit  = 10              // YouTube results offered on a catalog miss (step 10)
	expandArtists  = 3               // artists whose top tracks join the candidates (step 3)
	artistHints    = 3               // Last.fm track.search artists tried as likely; #1 can be a feat. credit
	artistTopLimit = 50              // top tracks fetched per artist
	expandTimeout  = 2 * time.Second // artist lookups slower than this are skipped
	suggestBudget  = 2 * time.Second // autocomplete ranking cut-off, under the bot's 2.5 s (SPEC §9 Latency)
)

// Searcher resolves user input to a Track (SPEC §7.1). Popularity may be nil.
type Searcher struct {
	Catalog    Catalog
	Popularity Popularity
	Audio      AudioSearch
	Clock      clock.Clock
	Log        *slog.Logger // per-step timings at Debug (SPEC §9 Latency); nil uses slog.Default
	// LookupHost resolves a URL's host for the local-network check; nil uses the system resolver.
	LookupHost func(ctx context.Context, host string) ([]netip.Addr, error)
}

// Search resolves input, a query or a URL. A URL or a confident query returns the Track to play.
// Otherwise the Track is nil and the SearchResult holds the choices to show.
func (s *Searcher) Search(ctx context.Context, input string) (*Track, SearchResult, error) {
	if id, ok := strings.CutPrefix(strings.TrimSpace(input), CatalogPrefix); ok {
		t, err := s.exact(ctx, id)
		return t, SearchResult{}, err
	}
	if u, ok := asURL(input); ok {
		if err := s.checkPublic(ctx, u); err != nil {
			return nil, SearchResult{}, fmt.Errorf("%w: %w", ErrBadURL, err)
		}
		start := s.Clock.Now()
		ref, err := s.Audio.Resolve(ctx, u)
		s.took("resolve url", start, "err", err)
		if err != nil {
			return nil, SearchResult{}, fmt.Errorf("%w: %w", ErrBadURL, err)
		}
		return &Track{Title: ref.Title, Artist: ref.Uploader, Duration: ref.Duration, Audio: ref}, SearchResult{}, nil
	}
	w := defaultWeights()
	q := Normalize(input)
	tracks, likely, err := s.candidates(ctx, q, input)
	if ctx.Err() != nil {
		return nil, SearchResult{}, ctx.Err()
	}
	// shortcut: a Deezer error is dropped, not logged (no logger here yet), add slog when search is wired in main.
	if err != nil || len(tracks) == 0 {
		res, err := s.fallback(ctx, q, w)
		return nil, res, err
	}
	res := decide(s.score(ctx, q, tracks, likely, w), w)
	if !res.Confident {
		return nil, res, nil
	}
	t, err := s.pick(ctx, &res)
	return t, res, err
}

// exact resolves an autocomplete pick: catalog track id, then its audio (SPEC §7.1 step 8).
func (s *Searcher) exact(ctx context.Context, id string) (*Track, error) {
	start := s.Clock.Now()
	ct, err := s.Catalog.Track(ctx, id)
	s.took("deezer track", start, "err", err)
	if err != nil {
		return nil, fmt.Errorf("catalog track %s: %w", id, err)
	}
	ref, err := s.FindAudio(ctx, ct)
	if err != nil {
		return nil, err
	}
	return &Track{Title: ct.Title, Artist: ct.Artist, Duration: ct.Duration, Audio: ref, Catalog: &ct}, nil
}

// Suggest lists catalog tracks for /play autocomplete, ranked the way Search ranks them (SPEC
// §7.1 steps 3–7) so the top suggestion is what a typed query plays: none for an empty query or
// a URL. After suggestBudget it ranks with what has arrived (no Last.fm), not nothing.
// It can return more than 25 tracks (artist expansion); callers cap the list.
func (s *Searcher) Suggest(ctx context.Context, query string) ([]CatalogTrack, error) {
	if _, ok := asURL(query); ok || strings.TrimSpace(query) == "" {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := s.Clock.AfterFunc(suggestBudget, cancel)
	defer timer.Stop()
	w := defaultWeights()
	q := Normalize(query)
	tracks, likely, err := s.candidates(ctx, q, query)
	if err != nil {
		return nil, err
	}
	res := decide(s.score(ctx, q, tracks, likely, w), w)
	out := make([]CatalogTrack, len(res.Candidates))
	for i, c := range res.Candidates {
		out[i] = c.Track
	}
	return out, nil
}

// FindAudio finds playable audio for t: YouTube Music songs first, then regular YouTube
// (SPEC §7.1 step 8). It returns ErrNoAudio when nothing matches.
func (s *Searcher) FindAudio(ctx context.Context, t CatalogTrack) (AudioRef, error) {
	w := defaultWeights()
	q := t.Artist + " " + t.Title
	// A YouTube Music failure still tries regular YouTube; its error is kept only if that fails too.
	start := s.Clock.Now()
	songs, songsErr := s.Audio.SearchSongs(ctx, q, songsLimit)
	s.took("audio search songs", start, "results", len(songs), "err", songsErr)
	for _, r := range songs {
		if audioMatches(t, r, w) {
			return s.withStream(ctx, r), nil
		}
	}
	start = s.Clock.Now()
	videos, err := s.Audio.SearchVideos(ctx, q, videosLimit)
	s.took("audio search videos", start, "results", len(videos), "err", err)
	if err != nil {
		if songsErr != nil {
			err = errors.Join(fmt.Errorf("search songs: %w", songsErr), err)
		}
		return AudioRef{}, fmt.Errorf("search videos %q: %w", q, err)
	}
	for _, r := range videos {
		if audioMatches(t, r, w) {
			return s.withStream(ctx, r), nil
		}
	}
	return AudioRef{}, ErrNoAudio
}

// withStream adds r's direct audio URL so playback skips yt-dlp's extraction (SPEC §9 Latency).
// Without one the Streamer runs yt-dlp, so a failure here is not an error.
func (s *Searcher) withStream(ctx context.Context, r AudioRef) AudioRef {
	start := s.Clock.Now()
	u, err := s.Audio.StreamURL(ctx, r)
	s.took("stream url", start, "err", err)
	if err == nil {
		r.Stream = u
	}
	return r
}

// took logs a search step's duration at Debug (SPEC §9 Latency).
func (s *Searcher) took(msg string, start time.Time, args ...any) {
	cmp.Or(s.Log, slog.Default()).Debug(msg, append([]any{"took", s.Clock.Now().Sub(start).Round(time.Millisecond)}, args...)...)
}

// score scores tracks with Last.fm listeners (SPEC §7.1 steps 5, 6), looked up for the first
// likely tracks and the popularityLimit best text scores among the rest. Last.fm counts per
// song name, so each (artist, song name) is looked up once and shared by all its versions.
func (s *Searcher) score(ctx context.Context, q Query, tracks []CatalogTrack, likely int, w weights) []Candidate {
	cands := make([]Candidate, len(tracks))
	for i, t := range tracks {
		cands[i] = scoreCandidate(q, t, 0, 0, w)
	}
	if s.Popularity == nil {
		return cands
	}
	var idx []int
	for i := likely; i < len(cands); i++ {
		idx = append(idx, i)
	}
	slices.SortStableFunc(idx, func(a, b int) int { return cmp.Compare(cands[b].TextScore, cands[a].TextScore) })
	idx = idx[:min(popularityLimit, len(idx))]
	for i := range likely {
		idx = append(idx, i)
	}

	type song struct{ artist, name string }
	key := func(t CatalogTrack) song { return song{t.Artist, songName(t)} }
	var songs []song
	for _, i := range idx {
		if k := key(tracks[i]); !slices.Contains(songs, k) {
			songs = append(songs, k)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := s.Clock.AfterFunc(popularityTimeout, cancel)
	defer timer.Stop()
	start := s.Clock.Now()
	type lookup struct {
		k song
		n int64
	}
	// Deezer's accented spelling can be Last.fm's near-empty page ("Jason Derülo": 14k against
	// Jason Derulo's millions), so an accented artist is also looked up unaccented, best count wins.
	type ask struct {
		k      song
		artist string
	}
	var asks []ask
	for _, k := range songs {
		asks = append(asks, ask{k, k.artist})
		if plain := fold(k.artist); plain != k.artist {
			asks = append(asks, ask{k, plain})
		}
	}
	done := make(chan lookup, len(asks)) // buffered: late lookups never block
	for _, a := range asks {
		go func() {
			var n int64
			defer func() {
				recover() // a failing optional service never fails a search (SPEC §5)
				done <- lookup{a.k, n}
			}()
			if v, err := s.Popularity.Listeners(ctx, a.artist, a.k.name); err == nil {
				n = v
			}
		}()
	}
	listeners := map[song]int64{}
	for range asks {
		select {
		case l := <-done:
			listeners[l.k] = max(listeners[l.k], l.n)
		case <-ctx.Done():
			// Counts are relative to the top one, so a partial set could hand a cover the full
			// score while the original's lookup is still out. Score without Last.fm instead.
			s.took("lastfm listeners", start, "lookups", len(asks), "timedOut", true)
			return cands
		}
	}
	s.took("lastfm listeners", start, "lookups", len(asks), "timedOut", false)
	var top int64
	for _, n := range listeners {
		top = max(top, n)
	}
	if top > 0 {
		for i, t := range tracks {
			cands[i] = scoreCandidate(q, t, listeners[key(t)], top, w)
		}
	}
	return cands
}

// candidates searches the catalog and adds the matching top tracks of the likely artists
// (SPEC §7.1 step 3): Deezer's search leaves out some originals (The Killers' studio
// "Mr. Brightside", Adele's "Rolling in the Deep") that its artist top tracks have.
// The likely tracks (the song by a likely artist) come first; likely is their count.
func (s *Searcher) candidates(ctx context.Context, q Query, input string) (tracks []CatalogTrack, likely int, err error) {
	start := s.Clock.Now()
	tracks, err = s.Catalog.Search(ctx, input, catalogLimit)
	s.took("deezer search", start, "results", len(tracks), "err", err)
	if err != nil || len(tracks) == 0 {
		return tracks, 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := s.Clock.AfterFunc(expandTimeout, cancel)
	defer timer.Stop()

	var hints []string
	if s.Popularity != nil {
		func() {
			defer func() { recover() }() // optional service (SPEC §5)
			start := s.Clock.Now()
			hints, _ = s.Popularity.TrackArtists(ctx, input, artistHints)
			s.took("lastfm artist hints", start, "results", len(hints))
		}()
	}
	start = s.Clock.Now()
	artists := likelyArtists(q, tracks, hints)
	found := make(chan []CatalogTrack, len(artists)) // buffered: late lookups never block
	for _, a := range artists {
		go func() {
			var top []CatalogTrack
			defer func() {
				recover() // a failed lookup only means fewer candidates
				found <- top
			}()
			top, _ = s.Catalog.ArtistTop(ctx, a, artistTopLimit)
		}()
	}
	var extra []CatalogTrack
	seen := map[string]bool{}
	for _, t := range tracks {
		seen[t.ID] = true
	}
wait:
	for range artists {
		select {
		case top := <-found:
			for _, t := range top {
				if !seen[t.ID] && songInQuery(q, t) {
					seen[t.ID] = true
					extra = append(extra, t)
				}
			}
		case <-ctx.Done():
			break wait // use the lookups that arrived
		}
	}
	s.took("artist top tracks", start, "artists", len(artists), "added", len(extra))
	var first, rest []CatalogTrack
	for _, t := range append(extra, tracks...) {
		if songInQuery(q, t) && slices.ContainsFunc(artists, func(a string) bool { return SameArtist(a, t.Artist) }) {
			first = append(first, t)
		} else {
			rest = append(rest, t)
		}
	}
	return append(first, rest...), len(first), nil
}

// likelyArtists picks up to expandArtists artist names, most likely first: the query words
// left over after the song name ("rolling in the deep adele" → "adele"), the artists of
// Last.fm's best artistHints track.search matches, then artists with several versions of the
// song among the results. Hints alone can fill every slot.
func likelyArtists(q Query, tracks []CatalogTrack, hints []string) []string {
	var out []string
	add := func(name string) {
		if len(out) < expandArtists && name != "" && !slices.ContainsFunc(out, func(o string) bool { return SameArtist(o, name) }) {
			out = append(out, name)
		}
	}
	var song []string // the longest result song name fully in the query
	count := map[string]int{}
	var order []string
	for _, t := range tracks {
		if !songInQuery(q, t) {
			continue
		}
		if base := Normalize(songName(t)).Tokens; len(base) > len(song) {
			song = base
		}
		k := strings.Join(Normalize(t.Artist).Tokens, " ")
		if count[k] == 0 {
			order = append(order, t.Artist)
		}
		count[k]++
	}
	var rest []string
	w := defaultWeights()
	for _, tok := range q.Tokens {
		if !slices.Contains(q.Variants, tok) && !slices.ContainsFunc(song, func(b string) bool { return tokenSim(tok, b, w) > 0 }) {
			rest = append(rest, tok)
		}
	}
	if len(song) > 0 {
		add(strings.Join(rest, " "))
	}
	for _, h := range hints {
		add(h)
	}
	for _, a := range order {
		if count[strings.Join(Normalize(a).Tokens, " ")] >= 2 {
			add(a)
		}
	}
	return out
}

// songInQuery reports whether every word of t's song name (title without qualifier) is in the
// query. Single letters are skipped ("Sweet Child O' Mine" is typed "sweet child of mine"),
// but a name needs at least one longer word, so "X" doesn't match every query.
func songInQuery(q Query, t CatalogTrack) bool {
	base := Normalize(songName(t)).Tokens
	w := defaultWeights()
	long := func(b string) bool { return len([]rune(b)) > 1 }
	return slices.ContainsFunc(base, long) && !slices.ContainsFunc(base, func(b string) bool {
		return long(b) && !slices.ContainsFunc(q.Tokens, func(tok string) bool { return tokenSim(tok, b, w) > 0 })
	})
}

// songName is the title without its version qualifier: "Hotel California (2013 Remaster)" →
// "Hotel California". Last.fm counts listeners per song name.
func songName(t CatalogTrack) string {
	base, _ := splitTitle(t.Title)
	return strings.TrimSpace(base)
}

// SameArtist compares artist names the way search reads them, ignoring a leading "the", so
// "Weeknd" is "The Weeknd" and "Édith Piaf" is "Edith Piaf".
func SameArtist(a, b string) bool {
	trim := func(s string) []string {
		t := Normalize(s).Tokens
		if len(t) > 1 && t[0] == "the" {
			t = t[1:]
		}
		return t
	}
	return slices.Equal(trim(a), trim(b))
}

// skipRetry reports whether c must not stand in for first when first has no audio: only the same
// song by the same artist may (never another artist's "Apologize"), a variant
// penalty means a missing studio track never plays a live one, and when first is the studio
// version, a later version of the same song whose qualifier isn't plainly studio is skipped too
// ("(from One Night In Malibu)" is a live concert). A variant pick ("(Live)") may still retry
// into another version of itself ("(Live at Wembley)").
func skipRetry(c, first Candidate) bool {
	if c.VariantPenalty > 0 || songKey(c.Track) != songKey(first.Track) {
		return true
	}
	return studioQualifier(first.Track.Title) && !studioQualifier(c.Track.Title)
}

// pick finds audio for the best candidate, then the next ones (SPEC §7.1 step 8.4), and points
// res.Chosen at the one that plays. Later candidates that skipRetry rejects are skipped. When
// none plays, the Track is nil and res.Candidates keeps only those not known to lack audio, so
// the caller shows them as choices (res stays Confident: the song was found, its audio wasn't).
// ErrNoAudio only when no candidate is left.
func (s *Searcher) pick(ctx context.Context, res *SearchResult) (*Track, error) {
	cands := res.Candidates
	tries := 0
	noAudio := map[int]bool{}
	for i, c := range cands {
		if i > 0 && skipRetry(c, cands[0]) {
			continue
		}
		if tries == audioTries {
			break
		}
		tries++
		ref, err := s.FindAudio(ctx, c.Track)
		if errors.Is(err, ErrNoAudio) {
			noAudio[i] = true
			continue
		}
		if err != nil {
			return nil, err
		}
		var alts []Candidate // "Not this one?" choices: never one already known to have no audio
		for j, a := range cands {
			if j != i && !noAudio[j] {
				alts = append(alts, a)
			}
		}
		res.Chosen = &cands[i]
		ct := c.Track
		return &Track{
			Title: ct.Title, Artist: ct.Artist, Duration: ct.Duration, Audio: ref,
			Catalog: &ct, Alternatives: alts,
		}, nil
	}
	var left []Candidate
	for i, c := range cands {
		if !noAudio[i] {
			left = append(left, c)
		}
	}
	if len(left) == 0 {
		return nil, ErrNoAudio
	}
	res.Candidates, res.Chosen = left, nil
	return nil, nil
}

// fallback ranks YouTube videos for q when the catalog has nothing (SPEC §7.1 step 10). The
// result is never confident.
func (s *Searcher) fallback(ctx context.Context, q Query, w weights) (SearchResult, error) {
	refs, err := s.Audio.SearchVideos(ctx, q.Raw, fallbackLimit)
	if err != nil {
		return SearchResult{}, fmt.Errorf("search videos %q: %w", q.Raw, err)
	}
	cands := make([]Candidate, len(refs))
	for i, r := range refs {
		c := scoreCandidate(q, CatalogTrack{Title: r.Title, Artist: r.Uploader, Duration: r.Duration}, 0, 0, w)
		// Video titles rarely follow "Song (Version)", so check variants across the whole title.
		// A leading "Artist - " variant the uploader also holds is a name: "Little Mix - Black
		// Magic" by Little Mix is no mix, but "Song (Live) - Artist" is live.
		lead, rest := "", r.Title
		if i := strings.Index(r.Title, " - "); i >= 0 {
			lead, rest = r.Title[:i], r.Title[i+3:]
		}
		held := variantsIn(r.Uploader)
		got := append(variantsIn(rest), minus(variantsIn(lead), held)...)
		slices.Sort(got)
		want := minus(q.Variants, held)
		slices.Sort(want)
		p := 0.0
		if !slices.Equal(slices.Compact(got), slices.Compact(want)) {
			p = w.variant
		}
		c.TotalScore += c.VariantPenalty - p
		c.VariantPenalty = p
		c.Audio = &refs[i]
		cands[i] = c
	}
	res := decide(cands, w)
	res.Chosen, res.Confident = nil, false
	return res, nil
}

// audioMatches reports whether ref is t's audio: close in duration (a little looser when title
// and artist match exactly), the same variants (a remix can be as long as the original), and a
// title + uploader containing t's song name and artist.
func audioMatches(t CatalogTrack, ref AudioRef, w weights) bool {
	tol := w.durationTolerance
	if SameArtist(ref.Uploader, t.Artist) && slices.Equal(Normalize(ref.Title).Tokens, Normalize(t.Title).Tokens) {
		tol = w.exactTolerance
	}
	if (ref.Duration - t.Duration).Abs() > tol {
		return false
	}
	base, qual := splitTitle(t.Title)
	// Variant words in the song name or artist ("Live - Lightning Crashes") aren't versions.
	if !slices.Equal(minus(variantsIn(ref.Title), variantsIn(base+" "+t.Artist)), variantsIn(qual)) {
		return false
	}
	want := Normalize(base + " " + t.Artist).Tokens
	return len(want) > 0 && overlap(want, Normalize(ref.Title+" "+ref.Uploader).Tokens, w) >= w.audioMatch
}

// asURL returns input trimmed if it is an http(s) URL.
func asURL(input string) (string, bool) {
	s := strings.TrimSpace(input)
	u, err := url.Parse(s)
	return s, err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
