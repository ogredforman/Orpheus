package player

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/store"
)

// sync waits until the worker has finished every step before this call.
func (h *harness) sync(t *testing.T) {
	t.Helper()
	if err := h.w.do(context.Background(), func(context.Context, *guildPlayer) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

// advanceUntil advances clk by step every few milliseconds until done reports true,
// for timers that other goroutines arm asynchronously.
func advanceUntil(t *testing.T, clk *clock.Fake, step time.Duration, done func() bool) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for !done() {
		select {
		case <-time.After(2 * time.Millisecond):
			clk.Advance(step)
		case <-timeout:
			t.Fatal("timed out")
		}
	}
}

func (v *fakeVoice) conn(i int) *fakeConn {
	v.mu.Lock()
	defer v.mu.Unlock()
	if i >= len(v.conns) {
		return nil
	}
	return v.conns[i]
}

func TestWorkerReconnect(t *testing.T) {
	tests := []struct {
		name      string
		failJoins int
		wantTries int // including the first join
	}{
		{"rejoins on the second try", 1, 3},
		{"gives up after three tries", 3, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &fakeStreamer{packets: 5, gate: make(chan struct{})}
			h := start(t, s, &fakeVoice{})
			h.enqueue(t, "one")
			h.enqueue(t, "two")
			h.eventLog(t, 1)
			s.gate <- struct{}{}
			s.gate <- struct{}{}

			h.v.mu.Lock()
			h.v.failNext = tt.failJoins
			c1 := h.v.conns[0]
			h.v.mu.Unlock()
			c1.disconnect(errors.New("dropped"))

			if tt.failJoins < reconnectTries {
				// Small steps so the new stream's stall watchdog never fires.
				advanceUntil(t, h.clk, 500*time.Millisecond, func() bool { return h.v.conn(1) != nil })
				close(s.gate)
				if got := h.historyTitles(t, 2); !slices.Equal(got, []string{"one", "two"}) {
					t.Errorf("history = %v", got)
				}
				// Old and new connection together got each packet of "one" once, in order.
				got := append(packetBytes(c1), packetBytes(h.v.conn(1))...)
				if want := []byte{1, 2, 3, 4, 5, 1, 2, 3, 4, 5}; !slices.Equal(got, want) {
					t.Errorf("packets = %v, want %v", got, want)
				}
			} else {
				advanceUntil(t, h.clk, 500*time.Millisecond, func() bool { return len(h.events) > 0 })
				if got := h.eventLog(t, 1); !slices.Equal(got, []string{"one left: " + ErrVoiceLost.Error()}) {
					t.Errorf("events = %v", got)
				}
				// The queue was cleared, so a new track plays at once on a fresh join.
				if _, pos := h.enqueue(t, "three"); pos != 0 {
					t.Errorf("position after giving up = %d, want 0", pos)
				}
				tt.wantTries++
			}
			h.v.mu.Lock()
			defer h.v.mu.Unlock()
			if h.v.tries != tt.wantTries {
				t.Errorf("join tries = %d, want %d", h.v.tries, tt.wantTries)
			}
			if c1.closes != 1 {
				t.Errorf("dropped conn closes = %d, want 1", c1.closes)
			}
		})
	}
}

func TestWorkerPanicRecovers(t *testing.T) {
	s := &fakeStreamer{packets: 1, gate: make(chan struct{})}
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")
	h.enqueue(t, "queued")

	err := h.w.do(context.Background(), func(context.Context, *guildPlayer) error { panic("boom") })
	if !errors.Is(err, ErrCrashed) {
		t.Fatalf("panicking command err = %v, want ErrCrashed", err)
	}
	want := []string{"one started", "one left: " + ErrCrashed.Error()}
	if got := h.eventLog(t, 2); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	if n := h.v.conn(0).closeCount(); n != 1 {
		t.Errorf("voice closes = %d, want 1", n)
	}

	// The next command finds a fresh player: it rejoins and plays, and the old queue is gone.
	close(s.gate)
	if _, pos := h.enqueue(t, "two"); pos != 0 {
		t.Errorf("position = %d, want 0", pos)
	}
	if got := h.historyTitles(t, 1); !slices.Equal(got, []string{"two"}) {
		t.Errorf("history = %v", got)
	}
	if h.v.conn(1) == nil {
		t.Error("did not rejoin voice")
	}
}

func TestWorkerStreamPanicSkips(t *testing.T) {
	s := &fakeStreamer{panicOpen: true}
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")
	want := []string{"one started", "one skipped: audio stream crashed: fake panic"}
	if got := h.eventLog(t, 2); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	if n := s.openCount(); n != 2 {
		t.Errorf("opens = %d, want 2 (one retry)", n)
	}
}

func TestWorkerTimeouts(t *testing.T) {
	tests := []struct {
		name     string
		settings store.GuildSettings
		alone    bool
		after    time.Duration
		want     error
	}{
		{"idle default", store.GuildSettings{}, false, defaultIdleTimeout, ErrIdle},
		{"idle from settings", store.GuildSettings{IdleTimeout: time.Minute}, false, time.Minute, ErrIdle},
		{"alone default", store.GuildSettings{}, true, defaultAloneTimeout, ErrAlone},
		{"alone from settings", store.GuildSettings{AloneTimeout: 30 * time.Second}, true, 30 * time.Second, ErrAlone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := start(t, &fakeStreamer{packets: 1}, &fakeVoice{})
			h.st.settings = tt.settings
			h.enqueue(t, "one")
			h.historyTitles(t, 1)
			h.eventLog(t, 2) // started, finished
			if err := h.w.SetAlone(context.Background(), tt.alone); err != nil {
				t.Fatal(err)
			}
			// do replies before the step's updateTimers runs; sync so the timer is armed before the clock moves.
			h.sync(t)

			h.clk.Advance(tt.after - time.Second)
			h.sync(t)
			if n := len(h.events); n != 0 {
				t.Fatalf("%d events before the timeout", n)
			}
			h.clk.Advance(time.Second)
			if e := recv(t, h.events); e.Kind != EventLeft || e.Err != tt.want {
				t.Errorf("event = %v %v, want left with %v", e.Kind, e.Err, tt.want)
			}
			if n := h.v.conn(0).closeCount(); n != 1 {
				t.Errorf("voice closes = %d, want 1", n)
			}
		})
	}
}

func TestWorkerAloneCancelled(t *testing.T) {
	h := start(t, &fakeStreamer{packets: 1}, &fakeVoice{})
	h.enqueue(t, "one")
	h.historyTitles(t, 1)
	h.eventLog(t, 2) // started, finished
	ctx := context.Background()
	h.w.SetAlone(ctx, true)
	h.sync(t) // arm the alone timer before the clock moves (see TestWorkerTimeouts)
	h.clk.Advance(time.Minute)
	h.w.SetAlone(ctx, false)
	h.sync(t)
	h.clk.Advance(2 * time.Minute) // past the alone deadline, before the idle one
	h.sync(t)
	h.sync(t)
	if n := len(h.events); n != 0 {
		t.Errorf("%d events after someone came back", n)
	}
	if n := h.v.conn(0).closeCount(); n != 0 {
		t.Errorf("voice closes = %d, want 0", n)
	}
}

// TestGuildIsolation checks SPEC §9 Resilience: a stream error and a panic in one guild's
// worker leave another guild's playback uninterrupted.
func TestGuildIsolation(t *testing.T) {
	sb := &fakeStreamer{packets: 20, gate: make(chan struct{})}
	b := start(t, sb, &fakeVoice{})
	b.enqueue(t, "steady")
	for range 5 {
		sb.gate <- struct{}{}
	}

	a := start(t, &fakeStreamer{packets: 5, failAfter: 1, failErr: errors.New("stream died")}, &fakeVoice{})
	a.enqueue(t, "flaky")
	want := []string{"flaky started", "flaky skipped: stream died"}
	if got := a.eventLog(t, 2); !slices.Equal(got, want) {
		t.Errorf("guild A events = %v, want %v", got, want)
	}
	if err := a.w.do(context.Background(), func(context.Context, *guildPlayer) error { panic("boom") }); !errors.Is(err, ErrCrashed) {
		t.Errorf("guild A panic err = %v", err)
	}

	close(sb.gate)
	if got := b.historyTitles(t, 1); !slices.Equal(got, []string{"steady"}) {
		t.Errorf("guild B history = %v", got)
	}
	if got := packetBytes(b.v.conn(0)); len(got) != 20 || got[19] != 20 {
		t.Errorf("guild B packets = %v, want 1..20", got)
	}
	if got := b.eventLog(t, 2); !slices.Equal(got, []string{"steady started", "finished"}) || len(b.events) != 0 {
		t.Errorf("guild B events = %v (+%d more), want only its start and end", got, len(b.events))
	}
}

// Someone disconnecting the bot is deliberate: the worker leaves without rejoining.
func TestWorkerUserDisconnect(t *testing.T) {
	s := &fakeStreamer{packets: 5, gate: make(chan struct{})}
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")
	h.enqueue(t, "two")
	h.eventLog(t, 1)

	c1 := h.v.conn(0)
	c1.disconnect(ErrDisconnected)
	advanceUntil(t, h.clk, 500*time.Millisecond, func() bool { return len(h.events) > 0 })
	if got := h.eventLog(t, 1); !slices.Equal(got, []string{"one left: " + ErrDisconnected.Error()}) {
		t.Errorf("events = %v", got)
	}
	h.clk.Advance(10 * reconnectBase << reconnectTries) // past every reconnect backoff
	h.v.mu.Lock()
	defer h.v.mu.Unlock()
	if h.v.tries != 1 || len(h.v.conns) != 1 {
		t.Errorf("join tries = %d, conns = %d; want no rejoin", h.v.tries, len(h.v.conns))
	}
	if c1.closes != 1 {
		t.Errorf("conn closes = %d, want 1", c1.closes)
	}
}
