package search

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// weights holds every scoring constant (SPEC §7.1 steps 4, 6, 7; §13 starting values).
// Tuned against the golden set; change values here only.
type weights struct {
	text      float64 // weight of the 0..1 text score
	rank      float64 // weight of the log-scaled Deezer rank
	listeners float64 // weight of the log-scaled Last.fm listener count
	variant   float64 // subtracted once when the candidate's variants differ from the query's

	recallShare float64 // share of the text score from query tokens matched; the rest is song-name tokens matched

	fuzzyMinLen1 int // tokens at least this long tolerate 1 edit
	fuzzyMinLen2 int // tokens at least this long tolerate 2 edits

	rankCap float64 // Deezer rank that scores as fully popular (linear: covers sit near half the original's rank)

	threshold float64 // best total below threshold*max is not confident
	margin    float64 // a different song within margin*max of the best is not confident

	durationTolerance time.Duration // audio must be within this of the catalog duration
	exactTolerance    time.Duration // ...or within this when its title and artist match exactly
	audioMatch        float64       // share of the song name + artist tokens audio title + uploader must match
}

// defaultWeights returns the current tuning (a func, so there is no package-level mutable state).
func defaultWeights() weights {
	return weights{
		text:      1.0,
		rank:      0.25,
		listeners: 0.25,
		variant:   0.5,

		recallShare: 0.8,

		fuzzyMinLen1: 4,
		fuzzyMinLen2: 8,

		rankCap: 1e6,

		threshold: 0.6,
		margin:    0.05,

		durationTolerance: 3 * time.Second,
		exactTolerance:    5 * time.Second, // OneRepublic's "Apologize": Deezer 3:25, YouTube Music 3:29
		audioMatch:        0.8,
	}
}

// relative is v/top in 0..1, and 0 when top is 0.
func relative(v, top int64) float64 {
	if top <= 0 {
		return 0
	}
	return min(1, max(0, float64(v)/float64(top)))
}

func (w weights) maxScore() float64 { return w.text + w.rank + w.listeners }

// textScore is the fuzzy token overlap between the query and the track, 0..1. Query tokens are
// matched against title + artist; the other direction uses the song name only, so leaving the
// artist or a qualifier ("(Remaster)", "(feat. X)") out of the query costs nothing. Variant
// qualifiers are handled by the variant penalty.
func textScore(q Query, t CatalogTrack, w weights) float64 {
	song := Normalize(songName(t)).Tokens
	if len(q.Tokens) == 0 || len(song) == 0 {
		return 0
	}
	all := append(Normalize(t.Title).Tokens, Normalize(t.Artist).Tokens...)
	return w.recallShare*overlap(q.Tokens, all, w) + (1-w.recallShare)*overlap(song, q.Tokens, w)
}

// overlap is the mean, over from, of each token's best fuzzy match in to.
func overlap(from, to []string, w weights) float64 {
	var sum float64
	for _, a := range from {
		best := 0.0
		for _, b := range to {
			best = max(best, tokenSim(a, b, w))
		}
		sum += best
	}
	return sum / float64(len(from))
}

// tokenSim is 1 for equal tokens, partial credit for a near match (typo, trailing letter), else 0.
func tokenSim(a, b string, w weights) float64 {
	if a == b {
		return 1
	}
	ra, rb := []rune(a), []rune(b)
	n := min(len(ra), len(rb))
	allowed := 0
	switch {
	case n >= w.fuzzyMinLen2:
		allowed = 2
	case n >= w.fuzzyMinLen1:
		allowed = 1
	}
	d := levenshtein(ra, rb)
	if d > allowed {
		return 0
	}
	return 1 - float64(d)/float64(max(len(ra), len(rb)))
}

func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// scoreCandidate computes all score parts for t (SPEC §7.1 step 6). listeners is 0 when Last.fm
// was skipped or failed; top is the most listeners among this search's candidates. Listeners
// score relative to top, because an original has 10–100× a cover's listeners, which a fixed
// log scale flattens to a few hundredths.
func scoreCandidate(q Query, t CatalogTrack, listeners, top int64, w weights) Candidate {
	c := Candidate{Track: t, Listeners: listeners}
	c.TextScore = textScore(q, t, w)
	c.PopularityScore = w.rank*min(1, max(0, float64(t.Rank)/w.rankCap)) +
		w.listeners*relative(listeners, top)
	// A variant the query didn't ask for, or one it asked for that the track lacks (SPEC §5).
	// Only the title's qualifier counts, so Oasis "Live Forever" is not a live version, and a
	// query word that is part of the song's name or artist ("live forever", the band Live) is
	// not a variant request.
	base, qual := splitTitle(t.Title)
	if !slices.Equal(DetectVariants(Normalize(qual).Tokens), minus(q.Variants, variantsIn(base+" "+t.Artist))) {
		c.VariantPenalty = w.variant
	}
	c.TotalScore = w.text*c.TextScore + c.PopularityScore - c.VariantPenalty
	return c
}

// decide ranks cands best first and decides whether the best is confident (SPEC §7.1 step 7).
func decide(cands []Candidate, w weights) SearchResult {
	slices.SortStableFunc(cands, func(a, b Candidate) int { return cmp.Compare(b.TotalScore, a.TotalScore) })
	res := SearchResult{Candidates: cands}
	if len(cands) == 0 {
		return res
	}
	best := cands[0]
	if best.TotalScore < w.threshold*w.maxScore() {
		return res
	}
	for _, c := range cands[1:] {
		if best.TotalScore-c.TotalScore >= w.margin*w.maxScore() {
			break
		}
		if songKey(c.Track) != songKey(best.Track) {
			return res
		}
	}
	res.Chosen, res.Confident = &cands[0], true
	return res
}

// songKey identifies a song across versions: the artist plus the title without its qualifier,
// so remasters and live versions share a key. A Deezer "A / B" pairing keeps B in its key, so
// "Love / Hate" is not the song "Love".
func songKey(t CatalogTrack) string {
	base, qual := splitTitle(t.Title)
	for rest, ok := strings.CutPrefix(qual, " / "); ok; rest, ok = strings.CutPrefix(qual, " / ") {
		var next string
		next, qual = splitTitle(rest)
		base += " " + next
	}
	return strings.Join(Normalize(t.Artist).Tokens, " ") + "\x00" + strings.Join(Normalize(base).Tokens, " ")
}

// splitTitle splits a title at its first " - ", " / " (Deezer's "A / B" pairing), "(", or "[" into
// the song name and the version qualifier ("Bohemian Rhapsody", "(Live Aid)"). A hyphen inside a
// word doesn't split, and a leading bracket is part of the name ("(I Can't Get No) Satisfaction (Mono)").
func splitTitle(title string) (base, qualifier string) {
	from := min(1, len(title)) // "" splits too: songKey passes what follows a trailing " / "
	if strings.HasPrefix(title, "(") || strings.HasPrefix(title, "[") {
		from = max(1, strings.IndexAny(title, ")]")+1)
	}
	cut := len(title)
	for _, sep := range []string{" - ", " / ", "(", "["} {
		if i := strings.Index(title[from:], sep); i >= 0 && from+i < cut {
			cut = from + i
		}
	}
	return title[:cut], title[cut:]
}

// variantsIn returns the variant words in s.
func variantsIn(s string) []string { return DetectVariants(Normalize(s).Tokens) }

// minus returns a without the elements of b, keeping a's order.
func minus(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(v string) bool { return slices.Contains(b, v) })
}
