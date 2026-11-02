// Package lastfm implements search.Popularity on the Last.fm API.
package lastfm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ogredforman/Orpheus/internal/search"
)

// trackInfoResponse is the Last.fm track.getInfo response (listeners is a string there).
type trackInfoResponse struct {
	Track struct {
		Listeners string `json:"listeners"`
		Artist    struct {
			Name string `json:"name"`
		} `json:"artist"`
	} `json:"track"`
}

// listeners parses the count. Autocorrect can answer for a different artist (an upload by
// "Stairway to Heaven" gets Led Zeppelin's count), so a different artist counts as unknown.
func (r trackInfoResponse) listeners(artist string) (int64, error) {
	if r.Track.Listeners == "" { // recorded "track not found" body: {"error":6,...}
		return 0, nil
	}
	if got := r.Track.Artist.Name; got != "" && !search.SameArtist(got, artist) {
		return 0, nil
	}
	n, err := strconv.ParseInt(r.Track.Listeners, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse listeners: %w", err)
	}
	return n, nil
}

// Fake is a search.Popularity that serves recorded Last.fm responses from
// <Dir>/lastfm/<search.FixtureKey(artist+" "+title)>.json (SPEC §10.4). Unknown pairs have 0 listeners.
// Set its fields before use; it is then safe for concurrent use.
type Fake struct {
	Dir string // fixtures root, e.g. testdata/search/fixtures
	Err error  // when set, every call returns it
}

var _ search.Popularity = (*Fake)(nil)

// Listeners returns the recorded listener count for artist and title.
func (f *Fake) Listeners(_ context.Context, artist, title string) (int64, error) {
	if f.Err != nil {
		return 0, f.Err
	}
	name := search.FixtureKey(artist+" "+title) + ".json"
	b, err := os.ReadFile(filepath.Join(f.Dir, "lastfm", name))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read lastfm fixture %s: %w", name, err)
	}
	var resp trackInfoResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		return 0, fmt.Errorf("parse lastfm fixture %s: %w", name, err)
	}
	n, err := resp.listeners(artist)
	if err != nil {
		return 0, fmt.Errorf("lastfm fixture %s: %w", name, err)
	}
	return n, nil
}

// TrackArtists returns the artists of the recorded track.search response at
// <Dir>/lastfm/search/<search.FixtureKey(query)>.json; a missing file means none.
func (f *Fake) TrackArtists(_ context.Context, query string, limit int) ([]string, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	name := search.FixtureKey(query) + ".json"
	b, err := os.ReadFile(filepath.Join(f.Dir, "lastfm", "search", name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read lastfm search fixture %s: %w", name, err)
	}
	var resp trackSearchResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		return nil, fmt.Errorf("parse lastfm search fixture %s: %w", name, err)
	}
	return resp.artists(limit), nil
}
