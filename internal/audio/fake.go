// Package audio finds and streams audio with yt-dlp and ffmpeg.
package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

// ErrNotFound is returned by Resolve for an unknown URL.
var ErrNotFound = errors.New("audio: not found")

// infoJSON is the subset of a yt-dlp info object Orpheus uses: the fields printed by
// infoTemplate, or a full `--dump-json` object.
type infoJSON struct {
	WebpageURL string   `json:"webpage_url"`
	Title      string   `json:"title"`
	Uploader   string   `json:"uploader"`
	Artists    []string `json:"artists"`  // set for YouTube Music songs
	Duration   float64  `json:"duration"` // seconds; may be fractional; null decodes as 0
}

func (i infoJSON) audioRef() search.AudioRef {
	uploader := strings.TrimSuffix(i.Uploader, " - Topic") // YouTube's auto-generated artist channels
	if len(i.Artists) > 0 {
		uploader = strings.Join(i.Artists, ", ")
	}
	return search.AudioRef{
		URL:      i.WebpageURL,
		Title:    i.Title,
		Uploader: uploader,
		Duration: time.Duration(i.Duration * float64(time.Second)),
	}
}

// decodeInfos decodes up to limit consecutive yt-dlp info objects (all when limit <= 0).
func decodeInfos(r io.Reader, limit int) ([]search.AudioRef, error) {
	var out []search.AudioRef
	dec := json.NewDecoder(r)
	for limit <= 0 || len(out) < limit {
		var info infoJSON
		if err := dec.Decode(&info); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		out = append(out, info.audioRef())
	}
	return out, nil
}

// FakeSearch is a search.AudioSearch that serves recorded yt-dlp output from <Dir>/ytdlp
// (SPEC §10.4): songs/<key>.jsonl, videos/<key>.jsonl, and resolve/<key(url)>.json, keyed by
// search.FixtureKey. Unknown queries return no results; unknown URLs return ErrNotFound.
// Set its fields before use; it is then safe for concurrent use.
type FakeSearch struct {
	Dir string // fixtures root, e.g. testdata/search/fixtures
	Err error  // when set, every call returns it
}

var _ search.AudioSearch = (*FakeSearch)(nil)

// SearchSongs returns up to limit YouTube Music "Songs" results (all when limit <= 0).
func (f *FakeSearch) SearchSongs(_ context.Context, query string, limit int) ([]search.AudioRef, error) {
	return f.list("songs", query, limit)
}

// SearchVideos returns up to limit regular YouTube results (all when limit <= 0).
func (f *FakeSearch) SearchVideos(_ context.Context, query string, limit int) ([]search.AudioRef, error) {
	return f.list("videos", query, limit)
}

// StreamURL returns "" (no direct URL; yt-dlp fixtures have none), or Err when set.
func (f *FakeSearch) StreamURL(context.Context, search.AudioRef) (string, error) { return "", f.Err }

// Resolve returns the recorded AudioRef for url.
func (f *FakeSearch) Resolve(_ context.Context, url string) (search.AudioRef, error) {
	if f.Err != nil {
		return search.AudioRef{}, f.Err
	}
	refs, err := f.read(filepath.Join("resolve", search.FixtureKey(url)+".json"), 1)
	if err != nil {
		return search.AudioRef{}, err
	}
	if len(refs) == 0 {
		return search.AudioRef{}, fmt.Errorf("resolve %s: %w", url, ErrNotFound)
	}
	return refs[0], nil
}

func (f *FakeSearch) list(kind, query string, limit int) ([]search.AudioRef, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	return f.read(filepath.Join(kind, search.FixtureKey(query)+".jsonl"), limit)
}

// read decodes up to limit consecutive JSON objects from a fixture; a missing file is empty.
func (f *FakeSearch) read(name string, limit int) ([]search.AudioRef, error) {
	b, err := os.ReadFile(filepath.Join(f.Dir, "ytdlp", name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read ytdlp fixture %s: %w", name, err)
	}
	refs, err := decodeInfos(bytes.NewReader(b), limit)
	if err != nil {
		return nil, fmt.Errorf("parse ytdlp fixture %s: %w", name, err)
	}
	return refs, nil
}
