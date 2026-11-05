package search

import "context"

// Catalog finds recordings in a music catalog (Deezer).
type Catalog interface {
	Search(ctx context.Context, query string, limit int) ([]CatalogTrack, error)
	Track(ctx context.Context, id string) (CatalogTrack, error) // for autocomplete picks
	// ArtistTop returns the most popular tracks of the artist named artist (no tracks when the
	// catalog has no artist by that name). Search misses some hits; this finds them (SPEC §7.1 step 3).
	ArtistTop(ctx context.Context, artist string, limit int) ([]CatalogTrack, error)
}

// Popularity reports listener counts (Last.fm). Failures must never fail a search.
type Popularity interface {
	Listeners(ctx context.Context, artist, title string) (int64, error)
	// TrackArtists returns the artists of the most-listened tracks matching query, best first.
	TrackArtists(ctx context.Context, query string, limit int) ([]string, error)
}

// AudioSearch finds playable audio (yt-dlp).
type AudioSearch interface {
	SearchSongs(ctx context.Context, query string, limit int) ([]AudioRef, error)  // YouTube Music "Songs"
	SearchVideos(ctx context.Context, query string, limit int) ([]AudioRef, error) // regular YouTube
	Resolve(ctx context.Context, url string) (AudioRef, error)
	// StreamURL returns a direct audio URL for ref (AudioRef.Stream), or "" when the source has none.
	StreamURL(ctx context.Context, ref AudioRef) (string, error)
}
