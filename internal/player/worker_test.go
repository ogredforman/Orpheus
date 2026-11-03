package player

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/store"
)

const (
	testGuild   = snowflake.ID(1)
	testChannel = snowflake.ID(42)
	testUser    = snowflake.ID(7)
)

var t0 = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

// fakeStore records history on a channel.
type fakeStore struct {
	history  chan store.HistoryEntry
	err      error
	settings store.GuildSettings // returned by GuildSettings; set before the first command
}

func (s *fakeStore) AddHistory(_ context.Context, e store.HistoryEntry) error {
	s.history <- e
	return s.err
}
func (s *fakeStore) History(context.Context, snowflake.ID, int, int) ([]store.HistoryEntry, error) {
	return nil, nil
}
func (s *fakeStore) GuildSettings(context.Context, snowflake.ID) (store.GuildSettings, error) {
	return s.settings, nil
}
func (s *fakeStore) SetGuildSettings(context.Context, store.GuildSettings) error { return nil }

type harness struct {
	w      *Worker
	clk    *clock.Fake
	s      *fakeStreamer
	v      *fakeVoice
	st     *fakeStore
	events chan Event
	cancel context.CancelFunc
}

func start(t *testing.T, s *fakeStreamer, v *fakeVoice) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{s: s, v: v, st: &fakeStore{history: make(chan store.HistoryEntry, 64)}, events: make(chan Event, 64), cancel: cancel}
	h.clk = clock.NewFake(t0)
	h.w = Start(ctx, testGuild, Deps{
		Streamer: s, Voice: v, Store: h.st, Clock: h.clk,
		OnEvent: func(e Event) { h.events <- e },
	})
	t.Cleanup(func() {
		cancel()
		<-h.w.done
	})
	return h
}

func track(title string) search.Track {
	return search.Track{Title: title, Artist: "A", Audio: search.AudioRef{URL: "https://yt/" + title}}
}

func (h *harness) enqueue(t *testing.T, title string) (uint64, int) {
	t.Helper()
	id, pos, err := h.w.Enqueue(context.Background(), testChannel, track(title), testUser)
	if err != nil {
		t.Fatalf("Enqueue %s: %v", title, err)
	}
	return id, pos
}

func recv[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

// historyTitles waits for n history writes and returns their titles.
func (h *harness) historyTitles(t *testing.T, n int) []string {
	t.Helper()
	var out []string
	for range n {
		out = append(out, recv(t, h.st.history).Title)
	}
	return out
}

func (h *harness) eventLog(t *testing.T, n int) []string {
	t.Helper()
	var out []string
	for range n {
		e := recv(t, h.events)
		s := e.Entry.Track.Title + " started"
		switch e.Kind {
		case EventSkipped:
			s = e.Entry.Track.Title + " skipped: " + e.Err.Error()
		case EventLeft:
			s = e.Entry.Track.Title + " left: " + e.Err.Error()
		}
		out = append(out, s)
	}
	return out
}

func packetBytes(c *fakeConn) []byte {
	var out []byte
	for _, p := range c.written() {
		out = append(out, p[0])
	}
	return out
}

func TestWorkerPlaysInOrder(t *testing.T) {
	s := &fakeStreamer{packets: 3, gate: make(chan struct{})}
	h := start(t, s, &fakeVoice{})
	if _, pos := h.enqueue(t, "one"); pos != 0 {
		t.Errorf("first pos = %d, want 0 (playing)", pos)
	}
	if _, pos := h.enqueue(t, "two"); pos != 1 {
		t.Errorf("second pos = %d, want 1", pos)
	}
	close(s.gate)

	if got := h.historyTitles(t, 2); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("history = %v", got)
	}
	if got := h.eventLog(t, 2); !slices.Equal(got, []string{"one started", "two started"}) {
		t.Errorf("events = %v", got)
	}
	if !slices.Equal(h.v.joins, []snowflake.ID{testChannel}) {
		t.Errorf("joins = %v, want one join", h.v.joins)
	}
	if got := packetBytes(h.v.conns[0]); !slices.Equal(got, []byte{1, 2, 3, 1, 2, 3}) {
		t.Errorf("packets = %v", got)
	}
}

func TestWorkerHistoryEntry(t *testing.T) {
	h := start(t, &fakeStreamer{packets: 1}, &fakeVoice{})
	tr := track("one")
	tr.Catalog = &search.CatalogTrack{ID: "dz1"}
	if _, _, err := h.w.Enqueue(context.Background(), testChannel, tr, testUser); err != nil {
		t.Fatal(err)
	}
	want := store.HistoryEntry{GuildID: testGuild, Title: "one", Artist: "A", SourceURL: "https://yt/one", CatalogID: "dz1", RequestedBy: testUser, PlayedAt: t0}
	if got := recv(t, h.st.history); got != want {
		t.Errorf("history = %+v, want %+v", got, want)
	}
}

func TestWorkerRetryResumes(t *testing.T) {
	boom := errors.New("url expired")
	s := &fakeStreamer{packets: 5, failAfter: 2, failErr: boom, failSources: 1}
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")

	if got := h.historyTitles(t, 1); !slices.Equal(got, []string{"one"}) {
		t.Errorf("history = %v", got)
	}
	if got := h.eventLog(t, 1); !slices.Equal(got, []string{"one started"}) {
		t.Errorf("events = %v", got)
	}
	if n := len(h.events); n != 0 {
		t.Errorf("%d extra events, want no skip", n)
	}
	if got := packetBytes(h.v.conns[0]); !slices.Equal(got, []byte{1, 2, 3, 4, 5}) {
		t.Errorf("packets = %v, want each once", got)
	}
	if n := s.openCount(); n != 2 {
		t.Errorf("opens = %d, want 2", n)
	}
}

func TestWorkerSkipsAfterRetry(t *testing.T) {
	boom := errors.New("stream died")
	tests := []struct {
		name  string
		s     *fakeStreamer
		opens int
	}{
		{"mid-stream failure", &fakeStreamer{packets: 5, failAfter: 2, failErr: boom, failSources: 2}, 3},
		{"open failure", &fakeStreamer{openErr: boom}, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := start(t, tt.s, &fakeVoice{})
			h.enqueue(t, "one")
			h.enqueue(t, "two")

			if got := h.historyTitles(t, 2); !slices.Equal(got, []string{"one", "two"}) {
				t.Errorf("history = %v", got)
			}
			want := []string{"one started", "one skipped: stream died", "two started"}
			if tt.s.openErr != nil {
				want = append(want, "two skipped: stream died")
			}
			if got := h.eventLog(t, len(want)); !slices.Equal(got, want) {
				t.Errorf("events = %v, want %v", got, want)
			}
			if n := tt.s.openCount(); n != tt.opens {
				t.Errorf("opens = %d, want %d", n, tt.opens)
			}
		})
	}
}

func TestWorkerQueueCommands(t *testing.T) {
	s := &fakeStreamer{packets: 1, gate: make(chan struct{})}
	h := start(t, s, &fakeVoice{})
	ctx := context.Background()
	playing, _ := h.enqueue(t, "a")
	_, _ = h.enqueue(t, "b")
	idC, _ := h.enqueue(t, "c")
	_, _ = h.enqueue(t, "d")

	if err := h.w.Move(ctx, 3, 1); err != nil { // d b c
		t.Fatal(err)
	}
	if err := h.w.Swap(ctx, 2, 3); err != nil { // d c b
		t.Fatal(err)
	}
	if err := h.w.Replace(ctx, idC, track("x")); err != nil { // d x b
		t.Fatal(err)
	}
	if err := h.w.Replace(ctx, playing, track("y")); err != nil { // the playing "a" restarts as "y"
		t.Fatal(err)
	}
	if e, pos, err := h.w.Entry(ctx, playing); err != nil || e.Track.Title != "y" || pos != 0 {
		t.Errorf("Entry(playing) = %q at %d, %v; want y at 0", e.Track.Title, pos, err)
	}
	if e, pos, err := h.w.Entry(ctx, idC); err != nil || e.Track.Title != "x" || pos != 2 {
		t.Errorf("Entry(c) = %q at %d, %v; want x at 2", e.Track.Title, pos, err)
	}
	if err := h.w.Move(ctx, 0, 1); !errors.Is(err, ErrPosition) {
		t.Errorf("move 0 err = %v, want ErrPosition", err)
	}
	if err := h.w.Swap(ctx, 1, 4); !errors.Is(err, ErrPosition) {
		t.Errorf("swap 4 err = %v, want ErrPosition", err)
	}
	close(s.gate)

	if got := h.historyTitles(t, 4); !slices.Equal(got, []string{"y", "d", "x", "b"}) {
		t.Errorf("played = %v", got)
	}
	if got := s.openedURLs()[:2]; !slices.Equal(got, []string{"https://yt/a", "https://yt/y"}) {
		t.Errorf("opened = %v, want a then its replacement y", got)
	}
	for _, id := range []uint64{playing, idC} {
		if _, _, err := h.w.Entry(ctx, id); !errors.Is(err, ErrStale) {
			t.Errorf("Entry(%d) after playing err = %v, want ErrStale", id, err)
		}
	}
	if err := h.w.Replace(ctx, playing, track("z")); !errors.Is(err, ErrStale) {
		t.Errorf("replace played err = %v, want ErrStale", err)
	}
}

func TestWorkerJoinError(t *testing.T) {
	boom := errors.New("no permission")
	h := start(t, &fakeStreamer{packets: 1}, &fakeVoice{joinErr: boom})
	if _, _, err := h.w.Enqueue(context.Background(), testChannel, track("one"), testUser); !errors.Is(err, boom) {
		t.Errorf("err = %v, want join error", err)
	}
}

func TestWorkerStop(t *testing.T) {
	s := &fakeStreamer{packets: 1, gate: make(chan struct{})}
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")
	h.cancel()
	<-h.w.done

	if _, _, err := h.w.Enqueue(context.Background(), testChannel, track("two"), testUser); !errors.Is(err, ErrStopped) {
		t.Errorf("Enqueue after stop err = %v, want ErrStopped", err)
	}
	c := h.v.conns[0]
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closes != 1 {
		t.Errorf("voice closes = %d, want 1", c.closes)
	}
}

func TestWorkerStalledStreamSkips(t *testing.T) {
	s := &fakeStreamer{packets: 1, gate: make(chan struct{})} // never released: NextPacket hangs
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")
	if got := h.eventLog(t, 1); !slices.Equal(got, []string{"one started"}) {
		t.Fatalf("events = %v", got)
	}
	// The pump arms its watchdog asynchronously, so keep advancing until the skip arrives.
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-h.events:
			if e.Kind != EventSkipped || !errors.Is(e.Err, errStalled) {
				t.Fatalf("event = %+v, want skip for a stall", e)
			}
			if n := s.openCount(); n != 2 {
				t.Errorf("opens = %d, want 2 (one retry)", n)
			}
			return
		case <-time.After(5 * time.Millisecond):
			h.clk.Advance(stallTimeout)
		case <-timeout:
			t.Fatal("timed out waiting for the skip")
		}
	}
}
