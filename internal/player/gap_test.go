package player

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/store"
)

// gapHarness starts a worker whose fakes advance clk by the given per-packet delays.
func gapHarness(t *testing.T, s *fakeStreamer, v *fakeVoice, clk *clock.Fake) (*Worker, *fakeStore, *lockedBuf) {
	t.Helper()
	buf := &lockedBuf{}
	st := &fakeStore{history: make(chan store.HistoryEntry, 8)}
	ctx, cancel := context.WithCancel(context.Background())
	w := Start(ctx, testGuild, Deps{Streamer: s, Voice: v, Store: st, Clock: clk, Log: slog.New(slog.NewTextHandler(buf, nil))})
	t.Cleanup(func() {
		cancel()
		<-w.done
	})
	return w, st, buf
}

func TestWorkerLogsAudioGaps(t *testing.T) {
	tests := []struct {
		name       string
		writeDelay map[int]time.Duration // voice: during write n
		want       []string              // substrings of the one gap line; nil = no gap line
	}{
		{name: "steady", writeDelay: map[int]time.Duration{2: frame, 3: gapMin}},
		{name: "voice stopped taking packets", writeDelay: map[int]time.Duration{4: 2 * time.Second},
			want: []string{"side=voice", "gap=2s", "at=60ms", "track=one", "guild="}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clk := clock.NewFake(t0)
			s := &fakeStreamer{packets: 5}
			v := &fakeVoice{clock: clk, writeDelay: tc.writeDelay}
			w, st, buf := gapHarness(t, s, v, clk)
			if _, _, err := w.Enqueue(context.Background(), testChannel, track("one"), testUser); err != nil {
				t.Fatal(err)
			}
			recv(t, st.history)

			got := buf.String()
			n := strings.Count(got, `msg="audio gap"`)
			if tc.want == nil {
				if n != 0 {
					t.Fatalf("unexpected gap line:\n%s", got)
				}
				return
			}
			if n != 1 {
				t.Fatalf("%d gap lines, want 1:\n%s", n, got)
			}
			for _, sub := range append(tc.want, "level=WARN") {
				if !strings.Contains(got, sub) {
					t.Errorf("gap line lacks %q:\n%s", sub, got)
				}
			}
		})
	}
}

// gated plays one track whose packets wait on s.gate, running between(n) once n packets are
// written, then lets the rest through and returns the log.
func gated(t *testing.T, between func(w *Worker, clk *clock.Fake), n int) string {
	t.Helper()
	clk := clock.NewFake(t0)
	s := &fakeStreamer{packets: 5, gate: make(chan struct{})}
	v := &fakeVoice{}
	w, st, buf := gapHarness(t, s, v, clk)
	if _, _, err := w.Enqueue(context.Background(), testChannel, track("one"), testUser); err != nil {
		t.Fatal(err)
	}
	for range n {
		s.gate <- struct{}{}
	}
	eventually(t, "packets written", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return len(v.conns) == 1 && len(v.conns[0].written()) == n
	})
	between(w, clk)
	close(s.gate)
	recv(t, st.history)
	return buf.String()
}

func TestWorkerLogsSourceGap(t *testing.T) {
	got := gated(t, func(_ *Worker, clk *clock.Fake) { clk.Advance(300 * time.Millisecond) }, 2)
	if n := strings.Count(got, `msg="audio gap"`); n != 1 {
		t.Fatalf("%d gap lines, want 1:\n%s", n, got)
	}
	for _, w := range []string{"level=WARN", "side=source", "gap=300ms", "at=40ms", "track=one", "guild="} {
		if !strings.Contains(got, w) {
			t.Errorf("gap line lacks %q:\n%s", w, got)
		}
	}
}

// Waits before a track's first packet (opening, skips, the next track) aren't gaps.
func TestWorkerFirstPacketIsNotAGap(t *testing.T) {
	got := gated(t, func(_ *Worker, clk *clock.Fake) { clk.Advance(5 * time.Second) }, 0)
	if strings.Contains(got, "audio gap") {
		t.Fatalf("track start logged as a gap:\n%s", got)
	}
}

// A pause, however long, is not a gap.
func TestWorkerPauseIsNotAGap(t *testing.T) {
	got := gated(t, func(w *Worker, clk *clock.Fake) {
		ctx := context.Background()
		if err := w.Pause(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Advance(10 * time.Second)
		if err := w.Resume(ctx); err != nil {
			t.Fatal(err)
		}
	}, 2)
	if strings.Contains(got, "audio gap") {
		t.Fatalf("pause logged as a gap:\n%s", got)
	}
}

// A voice drop logs one Warn line with what was playing, where, and how long since joining and
// since the last packet, whether or not the worker rejoins.
func TestWorkerLogsVoiceDrop(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"server failure", errors.New("voice gateway closed (code 4006): bye"), "rejoin=true"},
		{"removed", ErrDisconnected, "rejoin=false"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clk := clock.NewFake(t0)
			s := &fakeStreamer{packets: 5, gate: make(chan struct{})}
			v := &fakeVoice{}
			w, _, buf := gapHarness(t, s, v, clk)
			if _, _, err := w.Enqueue(context.Background(), testChannel, track("one"), testUser); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				s.gate <- struct{}{}
			}
			eventually(t, "packets written", func() bool {
				v.mu.Lock()
				defer v.mu.Unlock()
				return len(v.conns) == 1 && len(v.conns[0].written()) == 2
			})
			clk.Advance(3 * time.Second)
			v.conn(0).disconnect(tc.err)
			eventually(t, "drop logged", func() bool { return strings.Contains(buf.String(), `msg="Voice dropped."`) })

			got := buf.String()
			if n := strings.Count(got, `msg="Voice dropped."`); n != 1 {
				t.Fatalf("%d drop lines, want 1:\n%s", n, got)
			}
			for _, sub := range []string{"level=WARN", tc.want, "track=one", "at=40ms", "since_join=3s", "since_packet=3s", "guild=", "channel=", "err="} {
				if !strings.Contains(got, sub) {
					t.Errorf("drop line lacks %q:\n%s", sub, got)
				}
			}
		})
	}
}
