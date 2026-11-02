package search

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// countingService is a Catalog and Popularity that counts calls.
type countingService struct {
	mu    sync.Mutex
	calls int
	err   error
	n     int64
}

func (s *countingService) hit() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.err
}

func (s *countingService) Search(_ context.Context, q string, _ int) ([]CatalogTrack, error) {
	if err := s.hit(); err != nil {
		return nil, err
	}
	return []CatalogTrack{{ID: q}}, nil
}

func (s *countingService) Track(_ context.Context, id string) (CatalogTrack, error) {
	return CatalogTrack{ID: id}, s.hit()
}

func (s *countingService) Listeners(context.Context, string, string) (int64, error) {
	return s.n, s.hit()
}

func (s *countingService) ArtistTop(_ context.Context, a string, _ int) ([]CatalogTrack, error) {
	return []CatalogTrack{{ID: a}}, s.hit()
}

func (s *countingService) TrackArtists(_ context.Context, q string, _ int) ([]string, error) {
	return []string{q}, s.hit()
}

func TestCaches(t *testing.T) {
	ctx := context.Background()
	const ttl = time.Hour
	type step struct {
		advance time.Duration
		key     string
		err     error
	}
	cases := []struct {
		name  string
		steps []step
		calls int
	}{
		{"hit within TTL", []step{{key: "a"}, {advance: ttl - time.Second, key: "a"}}, 1},
		{"miss after TTL", []step{{key: "a"}, {advance: ttl, key: "a"}}, 2},
		{"keys separate", []step{{key: "a"}, {key: "b"}, {key: "a"}}, 2},
		{"errors not cached", []step{{key: "a", err: errors.New("down")}, {key: "a"}, {key: "a"}}, 2},
	}
	calls := map[string]func(c *CachedCatalog, p *CachedPopularity, key string) error{
		"Search": func(c *CachedCatalog, _ *CachedPopularity, k string) error {
			_, err := c.Search(ctx, k, 10)
			return err
		},
		"Track": func(c *CachedCatalog, _ *CachedPopularity, k string) error {
			_, err := c.Track(ctx, k)
			return err
		},
		"Listeners": func(_ *CachedCatalog, p *CachedPopularity, k string) error {
			_, err := p.Listeners(ctx, "artist", k)
			return err
		},
		"ArtistTop": func(c *CachedCatalog, _ *CachedPopularity, k string) error {
			_, err := c.ArtistTop(ctx, k, 50)
			return err
		},
		"TrackArtists": func(_ *CachedCatalog, p *CachedPopularity, k string) error {
			_, err := p.TrackArtists(ctx, k, 1)
			return err
		},
	}
	for method, call := range calls {
		for _, tc := range cases {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				svc := &countingService{}
				clk := clock.NewFake(time.Unix(0, 0))
				c := &CachedCatalog{Catalog: svc, Clock: clk, TTL: ttl}
				p := &CachedPopularity{Popularity: svc, Clock: clk, TTL: ttl}
				for _, s := range tc.steps {
					clk.Advance(s.advance)
					svc.err = s.err
					if err := call(c, p, s.key); !errors.Is(err, s.err) {
						t.Fatalf("err = %v, want %v", err, s.err)
					}
				}
				if svc.calls != tc.calls {
					t.Errorf("calls = %d, want %d", svc.calls, tc.calls)
				}
			})
		}
	}
}

func TestCachedPopularityCachesZero(t *testing.T) {
	svc := &countingService{}
	p := &CachedPopularity{Popularity: svc, Clock: clock.NewFake(time.Unix(0, 0))}
	for range 2 {
		if n, _ := p.Listeners(context.Background(), "a", "t"); n != 0 {
			t.Fatalf("n = %d", n)
		}
	}
	if svc.calls != 1 {
		t.Errorf("calls = %d, want 1", svc.calls)
	}
}

func TestCachedCatalogKeysOnLimit(t *testing.T) {
	svc := &countingService{}
	c := &CachedCatalog{Catalog: svc, Clock: clock.NewFake(time.Unix(0, 0))}
	c.Search(context.Background(), "a", 5)
	c.Search(context.Background(), "a", 10)
	if svc.calls != 2 {
		t.Errorf("calls = %d, want 2", svc.calls)
	}
}

func TestCachedCatalogReturnsCopy(t *testing.T) {
	c := &CachedCatalog{Catalog: &countingService{}, Clock: clock.NewFake(time.Unix(0, 0))}
	got, _ := c.Search(context.Background(), "a", 10)
	got[0].ID = "changed"
	if again, _ := c.Search(context.Background(), "a", 10); again[0].ID != "a" {
		t.Errorf("cached result was mutated: %q", again[0].ID)
	}
}

func TestTTLCacheBounded(t *testing.T) {
	var c ttlCache[int, int]
	now := time.Unix(0, 0)
	for i := range cacheMax - 1 {
		c.put(now, time.Minute, i, i)
	}
	c.put(now, time.Hour, -1, -1) // full now; the last entry outlives the rest
	later := now.Add(2 * time.Minute)
	c.put(later, time.Hour, cacheMax, 0) // expired entries are swept first
	if len(c.m) != 2 {
		t.Fatalf("after sweep len = %d, want 2", len(c.m))
	}
	if _, ok := c.get(later, -1); !ok {
		t.Error("live entry was evicted by the sweep")
	}
	for i := range cacheMax {
		c.put(later, time.Hour, i, i)
	}
	if len(c.m) > cacheMax {
		t.Errorf("len = %d, exceeds cacheMax %d", len(c.m), cacheMax)
	}
}

func TestCachesConcurrent(t *testing.T) {
	svc := &countingService{n: 5}
	p := &CachedPopularity{Popularity: svc, Clock: clock.NewFake(time.Unix(0, 0))}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n, err := p.Listeners(context.Background(), "a", fmt.Sprint(i%5)); err != nil || n != 5 {
				t.Errorf("Listeners = %d, %v", n, err)
			}
		}()
	}
	wg.Wait()
}
