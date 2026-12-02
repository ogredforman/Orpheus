package player

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// loopHarness joins voice and sets mode before anything is queued.
func loopHarness(t *testing.T, s *fakeStreamer, mode LoopMode) *harness {
	t.Helper()
	h := start(t, s, &fakeVoice{})
	ctx := context.Background()
	if err := h.w.Join(ctx, testChannel); err != nil {
		t.Fatal(err)
	}
	if err := h.w.SetLoop(ctx, mode); err != nil {
		t.Fatal(err)
	}
	return h // nothing plays yet, so no EventLoop
}

func TestLoopRepeats(t *testing.T) {
	tests := []struct {
		name  string
		mode  LoopMode
		songs []string
		want  []string // history, one row per play
	}{
		{"track", LoopTrack, []string{"one", "two"}, []string{"one", "one", "one"}},
		{"queue", LoopQueue, []string{"one", "two"}, []string{"one", "two", "one", "two"}},
		{"queue of one", LoopQueue, []string{"one"}, []string{"one", "one", "one"}},
		{"off", LoopOff, []string{"one", "two"}, []string{"one", "two"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &fakeStreamer{packets: 2, gate: make(chan struct{})}
			h := loopHarness(t, s, tt.mode)
			for _, song := range tt.songs {
				h.enqueue(t, song)
			}
			close(s.gate) // play freely; the first rows show the order
			if got := h.historyTitles(t, len(tt.want)); !slices.Equal(got, tt.want) {
				t.Errorf("history = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoopSkip(t *testing.T) {
	tests := []struct {
		name      string
		mode      LoopMode
		wantQueue []string
	}{
		{"track drops the skipped song", LoopTrack, []string{"three"}},
		{"queue keeps it at the back", LoopQueue, []string{"three", "one"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := loopHarness(t, &fakeStreamer{packets: 5, gate: make(chan struct{})}, tt.mode)
			ctx := context.Background()
			for _, song := range []string{"one", "two", "three"} {
				h.enqueue(t, song)
			}
			if err := h.w.Skip(ctx); err != nil {
				t.Fatal(err)
			}
			now, q, err := h.w.Queue(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range q {
				got = append(got, e.Track.Title)
			}
			if now == nil || now.Track.Title != "two" || !slices.Equal(got, tt.wantQueue) {
				t.Errorf("after skip: now %v, queue %v; want two, %v", now, got, tt.wantQueue)
			}
		})
	}
}

func TestLoopFailedSongNotRepeated(t *testing.T) {
	h := loopHarness(t, &fakeStreamer{openErr: errors.New("stream died")}, LoopTrack)
	h.enqueue(t, "one")
	want := []string{"one started", "one skipped: stream died", "finished"}
	if got := h.eventLog(t, 3); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestLoopEmptySongNotRepeated(t *testing.T) {
	h := loopHarness(t, &fakeStreamer{packets: 0}, LoopTrack)
	h.enqueue(t, "one")
	want := []string{"one started", "finished"}
	if got := h.eventLog(t, 2); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestLoopPreparesUpcoming(t *testing.T) {
	s := &fakeStreamer{packets: 5, gate: make(chan struct{})}
	h := loopHarness(t, s, LoopTrack)
	h.enqueue(t, "one")
	eventually(t, "the repeat prepared", func() bool { return s.openCount() == 2 })
	if err := h.w.SetLoop(context.Background(), LoopOff); err != nil {
		t.Fatal(err)
	}
	eventually(t, "loop off drops it", func() bool { return s.closeCount() == 1 })
}

func TestSetLoop(t *testing.T) {
	ctx := context.Background()
	h := start(t, &fakeStreamer{packets: 5, gate: make(chan struct{})}, &fakeVoice{})
	if err := h.w.SetLoop(ctx, LoopTrack); !errors.Is(err, ErrNotPlaying) {
		t.Errorf("SetLoop out of voice err = %v, want ErrNotPlaying", err)
	}
	h.enqueue(t, "one")
	if err := h.w.SetLoop(ctx, LoopQueue); err != nil {
		t.Fatal(err)
	}
	if err := h.w.SetLoop(ctx, LoopQueue); err != nil { // unchanged: no event
		t.Fatal(err)
	}
	if err := h.w.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"one started", "loop 2", "one left: " + ErrUserStopped.Error()}
	if got := h.eventLog(t, 3); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	h.enqueue(t, "two") // a new session starts with the loop off
	if e := recv(t, h.events); e.Kind != EventStarted || e.Loop != LoopOff {
		t.Errorf("after rejoin event = %+v, want started with loop off", e)
	}
}
