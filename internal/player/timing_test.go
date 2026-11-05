package player

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/store"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Only the /play that starts a song at once gets a timing line, logged on its first packet.
func TestWorkerLogsPlayTiming(t *testing.T) {
	var buf lockedBuf
	s := &fakeStreamer{packets: 1, gate: make(chan struct{})}
	st := &fakeStore{history: make(chan store.HistoryEntry, 8)}
	clk := clock.NewFake(t0)
	ctx, cancel := context.WithCancel(context.Background())
	w := Start(ctx, testGuild, Deps{Streamer: s, Voice: &fakeVoice{}, Store: st, Clock: clk, Log: slog.New(slog.NewTextHandler(&buf, nil))})
	t.Cleanup(func() {
		cancel()
		<-w.done
	})

	req := WithTiming(context.Background(), t0.Add(-3*time.Second), t0.Add(-time.Second))
	for _, title := range []string{"one", "two"} { // "two" waits in the queue
		if _, _, err := w.Enqueue(req, testChannel, track(title), testUser); err != nil {
			t.Fatal(err)
		}
	}
	close(s.gate)
	recv(t, st.history)
	recv(t, st.history)

	got := buf.String()
	if n := strings.Count(got, `msg="play timing"`); n != 1 {
		t.Fatalf("%d timing lines, want 1:\n%s", n, got)
	}
	if want := "search=2s join=1s first_audio=0s total=3s"; !strings.Contains(got, want) {
		t.Errorf("timing line lacks %q:\n%s", want, got)
	}
}
