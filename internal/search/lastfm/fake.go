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
	} `json:"track"`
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
	if resp.Track.Listeners == "" { // recorded "track not found" body: {"error":6,...}
		return 0, nil
	}
	n, err := strconv.ParseInt(resp.Track.Listeners, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse lastfm fixture %s listeners: %w", name, err)
	}
	return n, nil
}
