// Package search resolves a user query to the recording they meant (SPEC §7.1).
package search

import "time"

// CatalogTrack is a recording as known by a music catalog (Deezer).
type CatalogTrack struct {
	ID       string
	Title    string
	Artist   string
	Album    string
	Duration time.Duration
	ISRC     string
	Rank     int64  // catalog popularity rank; higher is more popular
	Cover    string // album cover image URL; empty when unknown
}

// Candidate is a CatalogTrack scored against a query.
type Candidate struct {
	Track           CatalogTrack
	TextScore       float64
	PopularityScore float64
	Listeners       int64
	VariantPenalty  float64
	TotalScore      float64
	Audio           *AudioRef // set only for catalog-miss choices, which are YouTube videos
}

// SearchResult is the outcome of resolving a query.
type SearchResult struct {
	Candidates []Candidate // ranked, best first
	Chosen     *Candidate  // nil when not confident
	Confident  bool
}

// AudioRef is a playable source for a track.
type AudioRef struct {
	URL string // YouTube, YouTube Music, or other yt-dlp-supported source
	// Stream is a direct audio URL ffmpeg plays without yt-dlp, or "" for none. It expires after
	// a few hours and holds the bot's IP, so it is never logged or shown.
	Stream   string
	Title    string
	Uploader string
	Duration time.Duration
}

// Track is what gets queued and played.
type Track struct {
	Title        string
	Artist       string
	Duration     time.Duration
	Audio        AudioRef
	Catalog      *CatalogTrack // nil for direct URLs
	Alternatives []Candidate   // remaining candidates, for "Not this one?"
}
