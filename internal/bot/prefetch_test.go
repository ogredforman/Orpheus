package bot

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

// gatedSearch reports each Search query and its ctx, then blocks until release or ctx ends.
type gatedSearch struct {
	Searcher
	started chan gated
	release chan struct{}
}

type gated struct {
	query string
	ctx   context.Context
}

func (s gatedSearch) Search(ctx context.Context, q string) (*search.Track, search.SearchResult, error) {
	s.started <- gated{q, ctx}
	select {
	case <-s.release:
		return nil, search.SearchResult{}, errors.New("released")
	case <-ctx.Done():
		return nil, search.SearchResult{}, ctx.Err()
	}
}

func newGated(h *harness) gatedSearch {
	s := gatedSearch{h.p.search, make(chan gated, 4), make(chan struct{})}
	h.p.search = s
	return s
}

func (h *harness) waitJoins(t *testing.T, n int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		h.voice.mu.Lock()
		got := len(h.voice.joins)
		h.voice.mu.Unlock()
		if got == n {
			return
		}
	}
	t.Fatalf("voice joins never reached %d", n)
}

func TestPlayJoinsWhileSearching(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	s := newGated(h)
	done := make(chan reply, 1)
	go func() { done <- h.p.play(context.Background(), req(alice), "anything") }()
	<-s.started
	h.waitJoins(t, 1) // joined while the search is still blocked
	close(s.release)
	if r := <-done; !r.ephemeral {
		t.Errorf("failed search reply = %+v, want an ephemeral error", r.msg)
	}
}

func TestPrefetchPick(t *testing.T) {
	dir := writeFixtures(t, map[string]string{
		"deezer/" + search.FixtureKey("song") + ".json": `{"data":[` +
			`{"id":7,"title":"Song A","duration":200,"rank":5,"artist":{"name":"Artist"}}]}`,
		"deezer/track/7.json": `{"id":7,"title":"Song A","duration":200,"rank":5,"artist":{"name":"Artist"}}`,
		"ytdlp/songs/" + search.FixtureKey("Artist Song A") + ".jsonl": `{"title":"Song A","uploader":"Artist","duration":200,"webpage_url":"https://yt/a"}`,
	})
	h := newPlays(t, dir)
	ctx := context.Background()
	h.p.suggest(ctx, alice, "song")
	h.p.pre.mu.Lock()
	f := h.p.pre.by[alice]
	h.p.pre.mu.Unlock()
	if f == nil || f.query != "dz:7" {
		t.Fatalf("prefetch = %+v, want dz:7", f)
	}
	<-f.done
	if f.out.err != nil {
		t.Fatalf("prefetch failed: %v", f.out.err)
	}
	if err := os.RemoveAll(dir); err != nil { // any search from here on fails
		t.Fatal(err)
	}

	if r := h.p.play(ctx, req(bob), "dz:7"); !r.ephemeral { // not bob's prefetch
		t.Errorf("bob's play = %+v, want an error without fixtures", r.msg)
	}
	r := h.p.play(ctx, req(alice), "dz:7")
	if r.ephemeral || !strings.Contains((*r.msg.Embeds)[0].Title, "Song A") {
		t.Errorf("alice's play = %+v, want the prefetched Song A", r.msg)
	}
	if _, ok := h.p.take(ctx, alice, "dz:7"); ok {
		t.Error("a prefetch was used twice")
	}
}

func TestPrefetchBounds(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	s := newGated(h)
	ctx := context.Background()

	h.p.prefetch(alice, "dz:1")
	first := <-s.started
	h.p.prefetch(alice, "dz:1") // same query: kept, not restarted
	h.p.prefetch(alice, "dz:2") // new top suggestion: the old one is cancelled
	second := <-s.started
	if first.query != "dz:1" || second.query != "dz:2" {
		t.Fatalf("searched %q then %q", first.query, second.query)
	}
	select {
	case <-first.ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("replaced prefetch was not cancelled")
	}
	if _, ok := h.p.take(ctx, alice, "dz:1"); ok {
		t.Error("took the replaced prefetch")
	}

	h.clock.Advance(prefetchTTL) // expiry cancels and forgets it
	select {
	case <-second.ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("expired prefetch was not cancelled")
	}
	if _, ok := h.p.take(ctx, alice, "dz:2"); ok {
		t.Error("took an expired prefetch")
	}
}
