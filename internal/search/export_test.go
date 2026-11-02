package search

import "context"

// CatalogLimit lets -record fetch the same number of Deezer results the pipeline asks for.
const CatalogLimit = catalogLimit

// Rank runs Search's catalog steps only (SPEC §7.1 steps 1–7): Deezer, Last.fm, scoring, and the
// confidence decision, without the audio lookup. The golden test grades this decision.
func (s *Searcher) Rank(ctx context.Context, input string) (SearchResult, error) {
	w := defaultWeights()
	q := Normalize(input)
	tracks, likely, err := s.candidates(ctx, q, input)
	if err != nil {
		return SearchResult{}, err
	}
	return decide(s.score(ctx, q, tracks, likely, w), w), nil
}

// SplitTitle exposes splitTitle so the golden test can grade by song name.
func SplitTitle(title string) (base, qualifier string) { return splitTitle(title) }
