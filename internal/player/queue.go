package player

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/ogredforman/Orpheus/internal/search"
)

// checkPos validates a 1-based queue position.
func checkPos(q []QueueEntry, pos int) error {
	if pos < 1 || pos > len(q) {
		return fmt.Errorf("%w: %d (the queue has %d)", ErrPosition, pos, len(q))
	}
	return nil
}

// move puts the entry at 1-based position from at position to.
func move(q []QueueEntry, from, to int) ([]QueueEntry, error) {
	if err := cmp.Or(checkPos(q, from), checkPos(q, to)); err != nil {
		return q, err
	}
	e := q[from-1]
	q = slices.Delete(q, from-1, from)
	return slices.Insert(q, to-1, e), nil
}

// swap exchanges the entries at 1-based positions a and b.
func swap(q []QueueEntry, a, b int) error {
	if err := cmp.Or(checkPos(q, a), checkPos(q, b)); err != nil {
		return err
	}
	q[a-1], q[b-1] = q[b-1], q[a-1]
	return nil
}

// remove takes the entry at 1-based position pos out of q and returns it.
func remove(q []QueueEntry, pos int) ([]QueueEntry, QueueEntry, error) {
	if err := checkPos(q, pos); err != nil {
		return q, QueueEntry{}, err
	}
	e := q[pos-1]
	return slices.Delete(q, pos-1, pos), e, nil
}

// replace swaps the track of the queued entry with id, keeping its id, requester, and position.
func replace(q []QueueEntry, id uint64, t search.Track) error {
	i := slices.IndexFunc(q, func(e QueueEntry) bool { return e.ID == id })
	if i < 0 {
		return ErrStale
	}
	q[i].Track = t
	return nil
}
