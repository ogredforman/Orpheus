package bot

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
)

// prefetchTTL is how long a prepared autocomplete pick is kept; stream URLs last hours.
const prefetchTTL = 2 * time.Minute

// searched is one Searcher.Search result.
type searched struct {
	track *search.Track
	res   search.SearchResult
	err   error
}

// prefetch is the search for one user's top autocomplete suggestion, run before they pick it
// so /play can start at once (SPEC §9 Latency).
type prefetch struct {
	query  string // "dz:<id>", exactly what /play receives when the suggestion is picked
	cancel context.CancelFunc
	done   chan struct{} // closed once out is set
	out    searched
	timer  clock.Timer
}

// prefetches holds at most one prefetch per user, so typing never piles up background searches.
type prefetches struct {
	mu sync.Mutex
	by map[snowflake.ID]*prefetch
}

// prefetch starts searching query for user in the background, cancelling that user's previous
// prefetch unless it's for the same query. It runs until shutdown, take, or prefetchTTL.
func (p *plays) prefetch(user snowflake.ID, query string) {
	p.pre.mu.Lock()
	defer p.pre.mu.Unlock()
	if old := p.pre.by[user]; old != nil {
		if old.query == query {
			return
		}
		p.dropLocked(user, old)
	}
	if p.pre.by == nil {
		p.pre.by = map[snowflake.ID]*prefetch{}
	}
	ctx, cancel := context.WithCancel(p.workers.ctx)
	f := &prefetch{query: query, cancel: cancel, done: make(chan struct{})}
	f.timer = p.clock.AfterFunc(prefetchTTL, func() {
		p.pre.mu.Lock()
		defer p.pre.mu.Unlock()
		if p.pre.by[user] == f {
			p.dropLocked(user, f)
		}
	})
	p.pre.by[user] = f
	go func() {
		defer close(f.done)
		defer func() { // runs before close: out is set when done closes
			if v := recover(); v != nil {
				f.out.err = fmt.Errorf("prefetch panicked: %v", v)
			}
		}()
		f.out.track, f.out.res, f.out.err = p.search.Search(ctx, query)
	}()
}

// dropLocked forgets and cancels user's prefetch f; the caller holds p.pre.mu.
func (p *plays) dropLocked(user snowflake.ID, f *prefetch) {
	delete(p.pre.by, user)
	f.timer.Stop()
	f.cancel()
}

// take returns user's prefetched result for query, waiting while it's still running. False when
// there is none, it failed, or ctx ends first; the caller then searches itself.
func (p *plays) take(ctx context.Context, user snowflake.ID, query string) (searched, bool) {
	p.pre.mu.Lock()
	f := p.pre.by[user]
	if f == nil || f.query != query {
		p.pre.mu.Unlock()
		return searched{}, false
	}
	delete(p.pre.by, user)
	f.timer.Stop()
	p.pre.mu.Unlock()
	defer f.cancel()
	select {
	case <-f.done:
	case <-ctx.Done():
		return searched{}, false
	}
	if f.out.err != nil {
		p.log.Debug("Prefetched pick failed; searching again.", "error", f.out.err)
		return searched{}, false
	}
	return f.out, true
}
