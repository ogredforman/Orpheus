package search

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// DefaultCacheTTL is used when a cache's TTL is zero. Catalog results and
// listener counts change slowly, and caching keeps Deezer usage low (SPEC §13).
const DefaultCacheTTL = 24 * time.Hour

// cacheMax bounds each cache's entry count so memory stays bounded.
const cacheMax = 10_000

type cacheEntry[V any] struct {
	val     V
	expires time.Time
}

// ttlCache is a concurrency-safe map whose entries expire after a TTL.
type ttlCache[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]cacheEntry[V]
}

func (c *ttlCache[K, V]) get(now time.Time, k K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || !now.Before(e.expires) {
		delete(c.m, k)
		var zero V
		return zero, false
	}
	return e.val, true
}

func (c *ttlCache[K, V]) put(now time.Time, ttl time.Duration, k K, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[K]cacheEntry[V])
	}
	if len(c.m) >= cacheMax {
		for key, e := range c.m {
			if !now.Before(e.expires) {
				delete(c.m, key)
			}
		}
		if len(c.m) >= cacheMax {
			clear(c.m) // shortcut: clears everything at the cap (no LRU), upgrade if a busy bot hits Deezer rate limits
		}
	}
	c.m[k] = cacheEntry[V]{val: v, expires: now.Add(ttl)}
}

// cached returns the cached value for k, or calls fetch and caches a
// successful result. Errors are never cached.
func cached[K comparable, V any](c *ttlCache[K, V], clk clock.Clock, ttl time.Duration, k K, fetch func() (V, error)) (V, error) {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	if v, ok := c.get(clk.Now(), k); ok {
		return v, nil
	}
	v, err := fetch()
	if err != nil {
		return v, err
	}
	c.put(clk.Now(), ttl, k, v)
	return v, nil
}

type searchKey struct {
	query string
	limit int
}

// CachedCatalog wraps a Catalog with in-memory TTL caches for Search and
// Track. Clock is required; the zero TTL means DefaultCacheTTL. Safe for
// concurrent use.
type CachedCatalog struct {
	Catalog Catalog
	Clock   clock.Clock
	TTL     time.Duration

	searches ttlCache[searchKey, []CatalogTrack]
	tracks   ttlCache[string, CatalogTrack]
	tops     ttlCache[searchKey, []CatalogTrack]
}

func (c *CachedCatalog) Search(ctx context.Context, query string, limit int) ([]CatalogTrack, error) {
	tracks, err := cached(&c.searches, c.Clock, c.TTL, searchKey{query, limit}, func() ([]CatalogTrack, error) {
		return c.Catalog.Search(ctx, query, limit)
	})
	return slices.Clone(tracks), err // callers may reorder; keep the cached copy intact
}

func (c *CachedCatalog) Track(ctx context.Context, id string) (CatalogTrack, error) {
	return cached(&c.tracks, c.Clock, c.TTL, id, func() (CatalogTrack, error) {
		return c.Catalog.Track(ctx, id)
	})
}

func (c *CachedCatalog) ArtistTop(ctx context.Context, artist string, limit int) ([]CatalogTrack, error) {
	tracks, err := cached(&c.tops, c.Clock, c.TTL, searchKey{artist, limit}, func() ([]CatalogTrack, error) {
		return c.Catalog.ArtistTop(ctx, artist, limit)
	})
	return slices.Clone(tracks), err
}

type listenersKey struct{ artist, title string }

// CachedPopularity wraps a Popularity with an in-memory TTL cache. Zero
// counts are cached too (Last.fm doesn't know the track). Clock is required;
// the zero TTL means DefaultCacheTTL. Safe for concurrent use.
type CachedPopularity struct {
	Popularity Popularity
	Clock      clock.Clock
	TTL        time.Duration

	listeners ttlCache[listenersKey, int64]
	artists   ttlCache[searchKey, []string]
}

func (c *CachedPopularity) Listeners(ctx context.Context, artist, title string) (int64, error) {
	return cached(&c.listeners, c.Clock, c.TTL, listenersKey{artist, title}, func() (int64, error) {
		return c.Popularity.Listeners(ctx, artist, title)
	})
}

func (c *CachedPopularity) TrackArtists(ctx context.Context, query string, limit int) ([]string, error) {
	artists, err := cached(&c.artists, c.Clock, c.TTL, searchKey{query, limit}, func() ([]string, error) {
		return c.Popularity.TrackArtists(ctx, query, limit)
	})
	return slices.Clone(artists), err
}
