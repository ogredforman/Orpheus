package search

import "context"

// Catalog finds recordings in a music catalog (Deezer).
type Catalog interface {
	Search(ctx context.Context, query string, limit int) ([]CatalogTrack, error)
	Track(ctx context.Context, id string) (CatalogTrack, error) // for autocomplete picks
}

// Popularity reports listener counts (Last.fm). Failures must never fail a search.
type Popularity interface {
	Listeners(ctx context.Context, artist, title string) (int64, error)
}

// AudioSearch finds playable audio (yt-dlp).
type AudioSearch interface {
	SearchSongs(ctx context.Context, query string, limit int) ([]AudioRef, error)  // YouTube Music "Songs"
	SearchVideos(ctx context.Context, query string, limit int) ([]AudioRef, error) // regular YouTube
	Resolve(ctx context.Context, url string) (AudioRef, error)
}
