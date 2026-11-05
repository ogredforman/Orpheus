package player

import (
	"errors"
	"slices"
	"testing"

	"github.com/ogredforman/Orpheus/internal/search"
)

func entries(ids ...uint64) []QueueEntry {
	q := make([]QueueEntry, len(ids))
	for i, id := range ids {
		q[i] = QueueEntry{ID: id}
	}
	return q
}

func ids(q []QueueEntry) []uint64 {
	out := make([]uint64, len(q))
	for i, e := range q {
		out[i] = e.ID
	}
	return out
}

func TestMoveSwap(t *testing.T) {
	tests := []struct {
		name    string
		op      func([]QueueEntry) ([]QueueEntry, error)
		want    []uint64
		wantErr error
	}{
		{"move last to first", func(q []QueueEntry) ([]QueueEntry, error) { return move(q, 3, 1) }, []uint64{3, 1, 2}, nil},
		{"move first to last", func(q []QueueEntry) ([]QueueEntry, error) { return move(q, 1, 3) }, []uint64{2, 3, 1}, nil},
		{"move to same place", func(q []QueueEntry) ([]QueueEntry, error) { return move(q, 2, 2) }, []uint64{1, 2, 3}, nil},
		{"move from 0", func(q []QueueEntry) ([]QueueEntry, error) { return move(q, 0, 1) }, []uint64{1, 2, 3}, ErrPosition},
		{"move to past end", func(q []QueueEntry) ([]QueueEntry, error) { return move(q, 1, 4) }, []uint64{1, 2, 3}, ErrPosition},
		{"swap ends", func(q []QueueEntry) ([]QueueEntry, error) { return q, swap(q, 1, 3) }, []uint64{3, 2, 1}, nil},
		{"swap same", func(q []QueueEntry) ([]QueueEntry, error) { return q, swap(q, 2, 2) }, []uint64{1, 2, 3}, nil},
		{"swap negative", func(q []QueueEntry) ([]QueueEntry, error) { return q, swap(q, -1, 2) }, []uint64{1, 2, 3}, ErrPosition},
		{"swap past end", func(q []QueueEntry) ([]QueueEntry, error) { return q, swap(q, 1, 4) }, []uint64{1, 2, 3}, ErrPosition},
		{"remove first", func(q []QueueEntry) ([]QueueEntry, error) { q, _, err := remove(q, 1); return q, err }, []uint64{2, 3}, nil},
		{"remove last", func(q []QueueEntry) ([]QueueEntry, error) { q, _, err := remove(q, 3); return q, err }, []uint64{1, 2}, nil},
		{"remove 0", func(q []QueueEntry) ([]QueueEntry, error) { q, _, err := remove(q, 0); return q, err }, []uint64{1, 2, 3}, ErrPosition},
		{"remove past end", func(q []QueueEntry) ([]QueueEntry, error) { q, _, err := remove(q, 4); return q, err }, []uint64{1, 2, 3}, ErrPosition},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q, err := tt.op(entries(1, 2, 3))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got := ids(q); !slices.Equal(got, tt.want) {
				t.Errorf("queue = %v, want %v", got, tt.want)
			}
		})
	}

	if _, err := move(nil, 1, 1); !errors.Is(err, ErrPosition) {
		t.Errorf("move on empty queue err = %v", err)
	}
	if _, _, err := remove(nil, 1); !errors.Is(err, ErrPosition) {
		t.Errorf("remove on empty queue err = %v", err)
	}
}

func TestReplace(t *testing.T) {
	q := entries(1, 2, 3)
	if err := replace(q, 2, search.Track{Title: "new"}); err != nil {
		t.Fatal(err)
	}
	if q[1].ID != 2 || q[1].Track.Title != "new" {
		t.Errorf("entry = %+v", q[1])
	}
	if err := replace(q, 9, search.Track{}); !errors.Is(err, ErrStale) {
		t.Errorf("stale id err = %v", err)
	}
}
