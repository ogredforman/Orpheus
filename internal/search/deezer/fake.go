// Package deezer implements search.Catalog on the Deezer API.
package deezer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

// ErrNotFound is returned by Track for an unknown id.
var ErrNotFound = errors.New("deezer: not found")

// trackJSON is one track object in a Deezer API response.
type trackJSON struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Duration int    `json:"duration"` // seconds
	Rank     int64  `json:"rank"`
	ISRC     string `json:"isrc"`
	Artist   struct {
		Name string `json:"name"`
	} `json:"artist"`
	Album struct {
		Title       string `json:"title"`
		CoverMedium string `json:"cover_medium"` // 250 px; a Discord thumbnail shows ~80 px
	} `json:"album"`
}

// searchResponse is the Deezer /search response.
type searchResponse struct {
	Data []trackJSON `json:"data"`
}

// tracks converts up to limit tracks (all when limit <= 0).
func (r searchResponse) tracks(limit int) []search.CatalogTrack {
	out := make([]search.CatalogTrack, 0, len(r.Data))
	for _, t := range r.Data {
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, t.catalogTrack())
	}
	return out
}

func (t trackJSON) catalogTrack() search.CatalogTrack {
	return search.CatalogTrack{
		ID:       strconv.FormatInt(t.ID, 10),
		Title:    t.Title,
		Artist:   t.Artist.Name,
		Album:    t.Album.Title,
		Duration: time.Duration(t.Duration) * time.Second,
		ISRC:     t.ISRC,
		Rank:     t.Rank,
		Cover:    t.Album.CoverMedium,
	}
}

// Fake is a search.Catalog that serves recorded Deezer responses from
// <Dir>/deezer/<search.FixtureKey(query)>.json (SPEC §10.4). An unknown query returns no tracks.
// Set its fields before use; it is then safe for concurrent use.
type Fake struct {
	Dir string // fixtures root, e.g. testdata/search/fixtures
	Err error  // when set, every call returns it
}

var _ search.Catalog = (*Fake)(nil)

// Search returns up to limit tracks (all when limit <= 0) from the query's fixture.
func (f *Fake) Search(_ context.Context, query string, limit int) ([]search.CatalogTrack, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	resp, err := f.load(search.FixtureKey(query) + ".json")
	if err != nil {
		return nil, err
	}
	return resp.tracks(limit), nil
}

// ArtistTop returns up to limit tracks from the recorded /artist/{id}/top response at
// <Dir>/deezer/artist/<search.FixtureKey(artist)>.json; a missing file means no tracks.
func (f *Fake) ArtistTop(_ context.Context, artist string, limit int) ([]search.CatalogTrack, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	resp, err := f.load(filepath.Join("artist", search.FixtureKey(artist)+".json"))
	if err != nil {
		return nil, err
	}
	return resp.tracks(limit), nil
}

// Track finds id in any Deezer fixture.
func (f *Fake) Track(_ context.Context, id string) (search.CatalogTrack, error) {
	if f.Err != nil {
		return search.CatalogTrack{}, f.Err
	}
	entries, err := os.ReadDir(filepath.Join(f.Dir, "deezer"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return search.CatalogTrack{}, fmt.Errorf("list deezer fixtures: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		resp, err := f.load(e.Name())
		if err != nil {
			return search.CatalogTrack{}, err
		}
		for _, t := range resp.Data {
			if strconv.FormatInt(t.ID, 10) == id {
				return t.catalogTrack(), nil
			}
		}
	}
	return search.CatalogTrack{}, fmt.Errorf("deezer track %s: %w", id, ErrNotFound)
}

// load reads one fixture; a missing file is an empty response.
func (f *Fake) load(name string) (searchResponse, error) {
	var resp searchResponse
	b, err := os.ReadFile(filepath.Join(f.Dir, "deezer", name))
	if errors.Is(err, fs.ErrNotExist) {
		return resp, nil
	}
	if err != nil {
		return resp, fmt.Errorf("read deezer fixture %s: %w", name, err)
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return resp, fmt.Errorf("parse deezer fixture %s: %w", name, err)
	}
	return resp, nil
}
