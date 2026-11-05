package search

import "testing"

func TestVariantRanking(t *testing.T) {
	studio := CatalogTrack{ID: "s", Title: "Bohemian Rhapsody - Remastered 2011", Artist: "Queen", Rank: 900000}
	live := CatalogTrack{ID: "l", Title: "Bohemian Rhapsody (Live Aid)", Artist: "Queen", Rank: 400000}
	cover := CatalogTrack{ID: "c", Title: "Bohemian Rhapsody (Cover)", Artist: "Queen Tribute Band", Rank: 50000}
	remix := CatalogTrack{ID: "r", Title: "Bohemian Rhapsody (Remix)", Artist: "Queen", Rank: 100000}

	tests := []struct {
		query string
		want  string
	}{
		{"bohemian rhapsody", "s"},
		{"queen bohemian rhapsody", "s"},
		{"bohemian rhapsody live", "l"},
		{"bohemian rhapsody remix", "r"},
		{"bohemian rhapsody cover", "c"},
	}
	w := defaultWeights()
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			q := Normalize(tt.query)
			var cands []Candidate
			// Popular studio listeners, so popularity favors the studio cut in every row.
			for _, tr := range []CatalogTrack{live, cover, remix, studio} {
				listeners := int64(10000)
				if tr.ID == "s" {
					listeners = 5000000
				}
				cands = append(cands, scoreCandidate(q, tr, listeners, 5000000, w))
			}
			res := decide(cands, w)
			if got := res.Candidates[0].Track.ID; got != tt.want {
				t.Errorf("best = %s, want %s; candidates: %+v", got, tt.want, res.Candidates)
			}
		})
	}
}

func TestTextScore(t *testing.T) {
	track := CatalogTrack{Title: "Don't Stop Believin'", Artist: "Journey"}
	w := defaultWeights()
	exact := textScore(Normalize("dont stop believing journey"), track, w)
	tests := []struct {
		query   string
		minimum float64
		maximum float64
	}{
		{"don't stop believin' journey", exact, exact},
		{"dont stop believin journey", 0.9, exact},  // trailing letter
		{"dont stop beleiving journy", 0.75, exact}, // typos
		{"hotel california eagles", 0, 0},           // nothing in common
		{"dont stop", 0.8 * w.recallShare, exact},   // partial query: full recall, low precision
	}
	// A non-variant qualifier the query leaves out costs nothing.
	remaster := textScore(Normalize("stairway to heaven"), CatalogTrack{Title: "Stairway to Heaven (Remaster)", Artist: "Led Zeppelin"}, w)
	plain := textScore(Normalize("stairway to heaven"), CatalogTrack{Title: "Stairway to Heaven", Artist: "Led Zeppelin"}, w)
	if remaster != plain {
		t.Errorf("remaster text %.3f, plain %.3f; want equal", remaster, plain)
	}
	if exact != 1 {
		t.Fatalf("exact match score = %v, want 1", exact)
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			got := textScore(Normalize(tt.query), track, w)
			if got < tt.minimum || got > tt.maximum {
				t.Errorf("textScore = %.3f, want in [%.3f, %.3f]", got, tt.minimum, tt.maximum)
			}
		})
	}
}

func TestVariantWordInSongName(t *testing.T) {
	w := defaultWeights()
	studio := CatalogTrack{ID: "s", Title: "Live Forever - Remastered", Artist: "Oasis", Rank: 700000}
	live := CatalogTrack{ID: "l", Title: "Live Forever (Live at Knebworth)", Artist: "Oasis", Rank: 300000}
	cover := CatalogTrack{ID: "c", Title: "Cover Me", Artist: "Bruce Springsteen", Rank: 600000}
	clubMix := CatalogTrack{ID: "m", Title: "Cupid's Chokehold (Club Mix)", Artist: "Gym Class Heroes"}
	radioMix := CatalogTrack{ID: "r", Title: "Cupid's Chokehold / Breakfast in America (Radio Mix)", Artist: "Gym Class Heroes"}
	mixTape := CatalogTrack{ID: "t", Title: "Mix Tape", Artist: "Brand New"}
	wings := CatalogTrack{ID: "w", Title: "Wings", Artist: "Little Mix"}
	tests := []struct {
		query       string
		track       CatalogTrack
		wantPenalty bool
	}{
		{"live forever oasis", studio, false},
		{"live forever oasis", live, true},
		{"forever oasis", studio, false},
		{"cover me springsteen", cover, false},
		{"cover me", cover, false},
		{"cupids chokehold", clubMix, true},
		{"cupids chokehold club mix", clubMix, false},
		{"cupids chokehold", radioMix, false},
		{"mix tape", mixTape, false},
		{"little mix wings", wings, false},
		{"wings", wings, false},
	}
	for _, tt := range tests {
		t.Run(tt.query+"/"+tt.track.Title, func(t *testing.T) {
			c := scoreCandidate(Normalize(tt.query), tt.track, 0, 0, w)
			if got := c.VariantPenalty > 0; got != tt.wantPenalty {
				t.Errorf("penalized = %v, want %v", got, tt.wantPenalty)
			}
		})
	}
}

func TestPopularityBreaksTextTie(t *testing.T) {
	w := defaultWeights()
	q := Normalize("hello")
	big := scoreCandidate(q, CatalogTrack{Title: "Hello", Artist: "Adele", Rank: 950000}, 3000000, 3000000, w)
	small := scoreCandidate(q, CatalogTrack{Title: "Hello", Artist: "Richie", Rank: 700000}, 0, 3000000, w)
	if big.TextScore != small.TextScore || big.TotalScore <= small.TotalScore {
		t.Errorf("big = %+v, small = %+v", big, small)
	}
}

func TestDecide(t *testing.T) {
	w := defaultWeights()
	top := w.maxScore()
	cand := func(title, artist string, total float64) Candidate {
		return Candidate{Track: CatalogTrack{Title: title, Artist: artist}, TotalScore: total}
	}
	tests := []struct {
		name      string
		cands     []Candidate
		confident bool
	}{
		{"empty", nil, false},
		{"single strong", []Candidate{cand("Hello", "Adele", 0.9*top)}, true},
		{"below threshold", []Candidate{cand("Hello", "Adele", 0.5*top)}, false},
		{"different song within margin", []Candidate{
			cand("Hello", "Adele", 0.9*top), cand("Hello", "Lionel Richie", 0.88*top)}, false},
		{"same song within margin", []Candidate{
			cand("Hello", "Adele", 0.9*top), cand("Hello (Live)", "Adele", 0.88*top)}, true},
		{"different song outside margin", []Candidate{
			cand("Hello", "Lionel Richie", 0.7*top), cand("Hello", "Adele", 0.9*top)}, true},
		{"hyphenated title is not a suffix", []Candidate{
			cand("Anti-Hero", "Taylor Swift", 0.9*top), cand("Anti-Love", "Taylor Swift", 0.88*top)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := decide(tt.cands, w)
			if res.Confident != tt.confident || (res.Chosen != nil) != tt.confident {
				t.Fatalf("confident = %v, chosen = %v; want confident %v", res.Confident, res.Chosen, tt.confident)
			}
			if tt.confident && res.Chosen.Track.Artist != "Adele" && res.Chosen.Track.Artist != "Taylor Swift" {
				t.Errorf("chosen = %+v", res.Chosen.Track)
			}
		})
	}
}

func TestSongKey(t *testing.T) {
	key := func(title string) string { return songKey(CatalogTrack{Title: title, Artist: "A"}) }
	tests := []struct {
		a, b string
		same bool
	}{
		{"Love", "Love (Live)", true},
		{"Love", "Love - Remastered", true},
		{"Love / Hate", "Love", false},
		{"Love / Hate (Radio Mix)", "Love / Hate", true},
		{"Love / Hate / Fear", "Love / Hate", false},
		{"Love / ", "Love", true},
	}
	for _, tt := range tests {
		if got := key(tt.a) == key(tt.b); got != tt.same {
			t.Errorf("songKey(%q) == songKey(%q) is %v, want %v", tt.a, tt.b, got, tt.same)
		}
	}
}

func TestSplitTitle(t *testing.T) {
	tests := []struct{ title, base, qual string }{
		{"Bohemian Rhapsody (Live Aid)", "Bohemian Rhapsody ", "(Live Aid)"},
		{"Live Forever - Remastered", "Live Forever", " - Remastered"},
		{"Cupid's Chokehold / Breakfast in America", "Cupid's Chokehold", " / Breakfast in America"},
		{"Love/Hate", "Love/Hate", ""},
		{"(I Can't Get No) Satisfaction (Mono)", "(I Can't Get No) Satisfaction ", "(Mono)"},
		{"Jay-Z", "Jay-Z", ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		if base, qual := splitTitle(tt.title); base != tt.base || qual != tt.qual {
			t.Errorf("splitTitle(%q) = %q, %q; want %q, %q", tt.title, base, qual, tt.base, tt.qual)
		}
	}
}
