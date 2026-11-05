package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// primaryTimeout bounds each Primary call; the native client answers in about 1 s (ADR 0001).
const primaryTimeout = 3 * time.Second

// ErrUnsupportedURL means an AudioSearch doesn't handle a link's site (the native client only knows
// YouTube); FallbackAudio passes such links to Fallback quietly.
var ErrUnsupportedURL = errors.New("audio search can't handle that link")

// FallbackAudio is an AudioSearch that asks Primary (the native YouTube client) first and Fallback
// (yt-dlp) when Primary errors, finds nothing, or takes longer than primaryTimeout (ADR 0001).
// Set its fields before use; it is then safe for concurrent use if both searches are.
type FallbackAudio struct {
	Primary, Fallback AudioSearch
	Clock             clock.Clock
	Log               *slog.Logger // nil = slog.Default()
}

var _ AudioSearch = (*FallbackAudio)(nil)

// SearchSongs searches YouTube Music "Songs".
func (f *FallbackAudio) SearchSongs(ctx context.Context, query string, limit int) ([]AudioRef, error) {
	return try(ctx, f, "search songs", func(ctx context.Context, a AudioSearch) ([]AudioRef, error) {
		return a.SearchSongs(ctx, query, limit)
	}, func(r []AudioRef) bool { return len(r) == 0 })
}

// SearchVideos searches regular YouTube.
func (f *FallbackAudio) SearchVideos(ctx context.Context, query string, limit int) ([]AudioRef, error) {
	return try(ctx, f, "search videos", func(ctx context.Context, a AudioSearch) ([]AudioRef, error) {
		return a.SearchVideos(ctx, query, limit)
	}, func(r []AudioRef) bool { return len(r) == 0 })
}

// Resolve reads a URL's metadata; Primary handles only YouTube links, so other sites go to Fallback.
func (f *FallbackAudio) Resolve(ctx context.Context, url string) (AudioRef, error) {
	return try(ctx, f, "resolve", func(ctx context.Context, a AudioSearch) (AudioRef, error) {
		return a.Resolve(ctx, url)
	}, func(AudioRef) bool { return false })
}

// StreamURL gets a direct audio URL; yt-dlp has none, so the Streamer pipes it instead.
func (f *FallbackAudio) StreamURL(ctx context.Context, ref AudioRef) (string, error) {
	return try(ctx, f, "stream url", func(ctx context.Context, a AudioSearch) (string, error) {
		return a.StreamURL(ctx, ref)
	}, func(u string) bool { return u == "" })
}

func try[T any](ctx context.Context, f *FallbackAudio, op string, call func(context.Context, AudioSearch) (T, error), empty func(T) bool) (T, error) {
	pctx, cancel := context.WithCancel(ctx)
	timer := f.Clock.AfterFunc(primaryTimeout, cancel)
	v, err := call(pctx, f.Primary)
	timer.Stop()
	cancel()
	if err == nil && !empty(v) {
		return v, nil
	}
	if ctx.Err() != nil { // the caller gave up, not Primary
		return v, ctx.Err()
	}
	log := f.Log
	if log == nil {
		log = slog.Default()
	}
	switch {
	case errors.Is(err, ErrUnsupportedURL):
		log.Debug("not a native audio link, using yt-dlp", "op", op)
	case err != nil:
		log.Warn("native audio search failed, using yt-dlp", "op", op, "err", err)
	default:
		log.Debug("native audio search found nothing, trying yt-dlp", "op", op)
	}
	v2, err2 := call(ctx, f.Fallback)
	if err2 != nil && err != nil {
		err2 = errors.Join(fmt.Errorf("native: %w", err), fmt.Errorf("fallback: %w", err2))
	}
	return v2, err2
}
