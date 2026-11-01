package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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

const (
	catalogLimit      = 25                      // Deezer results per search (SPEC §7.1 step 3)
	popularityLimit   = 10                      // Last.fm lookups per search, best text scores first (step 5)
	popularityTimeout = 1500 * time.Millisecond // Last.fm is skipped for lookups slower than this
	audioLimit        = 5                       // yt-dlp results checked per audio search (step 8)
	audioTries        = 3                       // candidates tried for audio before giving up (step 8.4)
	fallbackLimit     = 10                      // YouTube results offered on a catalog miss (step 10)
)

// Searcher resolves user input to a Track (SPEC §7.1). Popularity may be nil.
type Searcher struct {
	Catalog    Catalog
	Popularity Popularity
	Audio      AudioSearch
	Clock      clock.Clock
}

// Search resolves input, a query or a URL. A URL or a confident query returns the Track to play.
// Otherwise the Track is nil and the SearchResult holds the choices to show.
func (s *Searcher) Search(ctx context.Context, input string) (*Track, SearchResult, error) {
	if u, ok := asURL(input); ok {
		ref, err := s.Audio.Resolve(ctx, u)
		if err != nil {
			return nil, SearchResult{}, fmt.Errorf("%w: %w", ErrBadURL, err)
		}
		return &Track{Title: ref.Title, Artist: ref.Uploader, Duration: ref.Duration, Audio: ref}, SearchResult{}, nil
	}
	w := defaultWeights()
	q := Normalize(input)
	tracks, err := s.Catalog.Search(ctx, input, catalogLimit)
	if ctx.Err() != nil {
		return nil, SearchResult{}, ctx.Err()
	}
	// shortcut: a Deezer error is dropped, not logged (no logger here yet), add slog when search is wired in main.
	if err != nil || len(tracks) == 0 {
		res, err := s.fallback(ctx, q, w)
		return nil, res, err
	}
	res := decide(s.score(ctx, q, tracks, w), w)
	if !res.Confident {
		return nil, res, nil
	}
	t, err := s.pick(ctx, &res)
	return t, res, err
}

// FindAudio finds playable audio for t: YouTube Music songs first, then regular YouTube
// (SPEC §7.1 step 8). It returns ErrNoAudio when nothing matches.
func (s *Searcher) FindAudio(ctx context.Context, t CatalogTrack) (AudioRef, error) {
	w := defaultWeights()
	q := t.Artist + " " + t.Title
	songs, err := s.Audio.SearchSongs(ctx, q, audioLimit)
	if err != nil {
		return AudioRef{}, fmt.Errorf("search songs %q: %w", q, err)
	}
	for _, r := range songs {
		if audioMatches(t, r, w) {
			return r, nil
		}
	}
	videos, err := s.Audio.SearchVideos(ctx, q, audioLimit)
	if err != nil {
		return AudioRef{}, fmt.Errorf("search videos %q: %w", q, err)
	}
	for _, r := range videos {
		if audioMatches(t, r, w) {
			return r, nil
		}
	}
	return AudioRef{}, ErrNoAudio
}

// score scores tracks, with Last.fm listeners for the best text matches (SPEC §7.1 steps 5, 6).
func (s *Searcher) score(ctx context.Context, q Query, tracks []CatalogTrack, w weights) []Candidate {
	cands := make([]Candidate, len(tracks))
	for i, t := range tracks {
		cands[i] = scoreCandidate(q, t, 0, w)
	}
	if s.Popularity == nil {
		return cands
	}
	idx := make([]int, len(cands))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int { return cmp.Compare(cands[b].TextScore, cands[a].TextScore) })
	idx = idx[:min(popularityLimit, len(idx))]

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := s.Clock.AfterFunc(popularityTimeout, cancel)
	defer timer.Stop()
	type lookup struct {
		i int
		n int64
	}
	done := make(chan lookup, len(idx)) // buffered: late lookups never block
	for _, i := range idx {
		go func() {
			var n int64
			defer func() {
				recover() // a failing optional service never fails a search (SPEC §5)
				done <- lookup{i, n}
			}()
			if v, err := s.Popularity.Listeners(ctx, tracks[i].Artist, tracks[i].Title); err == nil {
				n = v
			}
		}()
	}
	for range idx {
		select {
		case l := <-done:
			if l.n > 0 {
				cands[l.i] = scoreCandidate(q, tracks[l.i], l.n, w)
			}
		case <-ctx.Done():
			return cands
		}
	}
	return cands
}

// pick finds audio for the best candidate, then the next ones (SPEC §7.1 step 8.4), and points
// res.Chosen at the one that plays. Later candidates with a variant penalty are skipped so a
// missing studio track never plays a live one.
func (s *Searcher) pick(ctx context.Context, res *SearchResult) (*Track, error) {
	cands := res.Candidates
	tries := 0
	noAudio := map[int]bool{}
	for i, c := range cands {
		if i > 0 && c.VariantPenalty > 0 {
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
	return nil, ErrNoAudio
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
		c := scoreCandidate(q, CatalogTrack{Title: r.Title, Artist: r.Uploader, Duration: r.Duration}, 0, w)
		// Video titles rarely follow "Song (Version)", so check variants across the whole title.
		p := 0.0
		if !slices.Equal(variantsIn(r.Title), q.Variants) {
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

// audioMatches reports whether ref is t's audio: close in duration, the same variants (a remix
// can be as long as the original), and a title + uploader containing t's song name and artist.
func audioMatches(t CatalogTrack, ref AudioRef, w weights) bool {
	if (ref.Duration - t.Duration).Abs() > w.durationTolerance {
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
