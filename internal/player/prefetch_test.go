package player

import (
	"context"
	"slices"
	"testing"
	"time"
)

// eventually fails t unless cond becomes true within 5 s; pumps run on their own goroutines.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestWorkerPreparesNext(t *testing.T) {
	s := &fakeStreamer{packets: 3, gate: make(chan struct{})}
	h := start(t, s, &fakeVoice{})
	h.enqueue(t, "one")
	h.enqueue(t, "two")
	h.enqueue(t, "three")
	eventually(t, "two prepared", func() bool { return slices.Contains(s.openedURLs(), "https://yt/two") })
	if slices.Contains(s.openedURLs(), "https://yt/three") {
		t.Error("three opened early; only the next entry should be")
	}

	if err := h.w.Skip(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(s.gate) // two plays from its prepared stream, then three the same way after a natural end

	if got := h.historyTitles(t, 3); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Errorf("history = %v", got)
	}
	got := s.openedURLs()
	slices.Sort(got)
	if want := []string{"https://yt/one", "https://yt/three", "https://yt/two"}; !slices.Equal(got, want) {
		t.Errorf("opened = %v, want each once", got)
	}
}

func TestWorkerDropsStalePrepared(t *testing.T) {
	s := &fakeStreamer{packets: 1, gate: make(chan struct{})} // never released: nothing finishes
	h := start(t, s, &fakeVoice{})
	ctx := context.Background()
	h.enqueue(t, "a")
	h.enqueue(t, "b")
	idC, _ := h.enqueue(t, "c")
	eventually(t, "b prepared", func() bool { return s.openCount() == 2 })

	steps := []struct {
		name string
		do   func() error
		next string
	}{
		{"move", func() error { return h.w.Move(ctx, 2, 1) }, "https://yt/c"},
		{"swap", func() error { return h.w.Swap(ctx, 1, 2) }, "https://yt/b"},
		{"replace", func() error {
			_, q, err := h.w.Queue(ctx)
			if err != nil {
				return err
			}
			return h.w.Replace(ctx, q[0].ID, track("x"))
		}, "https://yt/x"},
		{"replace a later entry", func() error { return h.w.Replace(ctx, idC, track("z")) }, ""},
		{"shuffle", func() error { _, err := h.w.Shuffle(ctx, reverse); return err }, "https://yt/z"},
		{"remove", func() error { _, err := h.w.Remove(ctx, 1); return err }, "https://yt/x"},
	}
	opens := 2
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if st.next == "" {
			continue // the first entry is unchanged: its stream stays
		}
		opens++
		eventually(t, st.name+" prepares "+st.next, func() bool {
			u := s.openedURLs()
			return len(u) == opens && u[opens-1] == st.next
		})
		eventually(t, st.name+" closes the old stream", func() bool { return s.closeCount() == opens-2 })
	}

	if n, err := h.w.Clear(ctx); err != nil || n != 1 {
		t.Fatalf("Clear = %d, %v; want 1", n, err)
	}
	eventually(t, "clear closes the prepared stream", func() bool { return s.closeCount() == opens-1 })

	if err := h.w.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "every source closed", func() bool { return s.closeCount() == s.openCount() })
	if n := s.openCount(); n != opens {
		t.Errorf("opens = %d, want %d", n, opens)
	}
}

// reverse is a deterministic Shuffle order: it reverses the queue.
func reverse(n int, swap func(i, j int)) {
	for i := range n / 2 {
		swap(i, n-1-i)
	}
}
