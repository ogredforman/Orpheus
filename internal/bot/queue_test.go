package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/search"
)

func entries(n int) []player.QueueEntry {
	q := make([]player.QueueEntry, n)
	for i := range q {
		q[i] = player.QueueEntry{ID: uint64(i + 1), Track: search.Track{Title: fmt.Sprintf("Song %d", i+1), Artist: "A", Duration: time.Minute}, RequestedBy: alice}
	}
	return q
}

func TestQueuePage(t *testing.T) {
	now := &player.QueueEntry{Track: search.Track{Title: "Now", Artist: "B", Duration: 2 * time.Minute}, RequestedBy: bob}
	tests := []struct {
		name       string
		now        *player.QueueEntry
		n, page    int
		want       []string // in the description (or content when empty)
		notWant    []string
		footer     string
		prev, next bool // disabled
	}{
		{"empty", nil, 0, 1, []string{"queue is empty"}, nil, "", false, false},
		{"only playing", now, 0, 1, []string{"**Now playing:** Now — B (2:00) · <@200>", "Nothing is waiting"}, nil, "Page 1/1 · 0 songs waiting · 2:00 total", true, true},
		{"one waiting", nil, 1, 1, []string{"**1.** Song 1 — A (1:00)"}, nil, "Page 1/1 · 1 song waiting · 1:00 total", true, true},
		{"first of three", now, 25, 1, []string{"**1.** Song 1 ", "**10.** Song 10 "}, []string{"**11.**"}, "Page 1/3 · 25 songs waiting · 27:00 total", true, false},
		{"middle", now, 25, 2, []string{"**11.** Song 11 ", "**20.** Song 20 "}, []string{"**10.**", "**21.**"}, "Page 2/3", false, false},
		{"clamped high", now, 25, 9, []string{"**21.**", "**25.**"}, []string{"**20.**"}, "Page 3/3", false, true},
		{"clamped low", now, 25, 0, []string{"**1.** "}, nil, "Page 1/3", true, false},
	}
	for _, tt := range tests {
		m := queuePage(tt.now, entries(tt.n), tt.page)
		if tt.n == 0 && tt.now == nil {
			if !strings.Contains(body(m), tt.want[0]) || len(*m.Components) != 0 {
				t.Errorf("%s: got %q", tt.name, body(m))
			}
			continue
		}
		e := (*m.Embeds)[0]
		for _, w := range tt.want {
			if !strings.Contains(e.Description, w) {
				t.Errorf("%s: description lacks %q:\n%s", tt.name, w, e.Description)
			}
		}
		for _, w := range tt.notWant {
			if strings.Contains(e.Description, w) {
				t.Errorf("%s: description has %q:\n%s", tt.name, w, e.Description)
			}
		}
		if !strings.HasPrefix(e.Footer.Text, tt.footer) {
			t.Errorf("%s: footer = %q, want prefix %q", tt.name, e.Footer.Text, tt.footer)
		}
		row := (*m.Components)[0].(discord.ActionRowComponent).Components
		prev, next := row[0].(discord.ButtonComponent), row[1].(discord.ButtonComponent)
		if prev.Disabled != tt.prev || next.Disabled != tt.next {
			t.Errorf("%s: buttons disabled = %v/%v, want %v/%v", tt.name, prev.Disabled, next.Disabled, tt.prev, tt.next)
		}
	}
}

func TestReorder(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	if res := h.p.reorder(ctx, guild, "move", 1, 2); !strings.Contains(body(res.msg), "queue is empty") {
		t.Errorf("empty queue: %q", body(res.msg))
	}
	for range 4 { // one playing, three waiting
		h.p.play(ctx, req(alice), hbfs)
	}
	tests := []struct {
		sub       string
		a, b      int
		want      string
		ephemeral bool
	}{
		{"move", 1, 3, "to spot 3.", false},
		{"swap", 1, 2, "(now 1) and", false},
		{"move", 0, 2, "no song at spot 0. The queue has 3 songs, numbered 1 to 3", true},
		{"move", 2, 4, "no song at spot 4.", true},
		{"swap", 5, 1, "no song at spot 5.", true},
		{"rotate", 1, 2, "doesn't exist", true},
	}
	for _, tt := range tests {
		res := h.p.reorder(ctx, guild, tt.sub, tt.a, tt.b)
		if res.ephemeral != tt.ephemeral || !strings.Contains(body(res.msg), tt.want) {
			t.Errorf("%s %d %d = %q (ephemeral %v), want %q", tt.sub, tt.a, tt.b, body(res.msg), res.ephemeral, tt.want)
		}
	}
	if res := h.p.showQueue(ctx, guild, 1); !strings.Contains((*res.msg.Embeds)[0].Footer.Text, "3 songs waiting") {
		t.Errorf("showQueue footer = %q", (*res.msg.Embeds)[0].Footer.Text)
	}
}

func TestRemove(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	if res := h.p.remove(ctx, guild, 1); !res.ephemeral || !strings.Contains(body(res.msg), "nothing to remove") {
		t.Errorf("empty queue: %q", body(res.msg))
	}
	for range 3 { // one playing, two waiting
		h.p.play(ctx, req(alice), hbfs)
	}
	if res := h.p.remove(ctx, guild, 3); !res.ephemeral || !strings.Contains(body(res.msg), "no song at spot 3. The queue has 2 songs") {
		t.Errorf("past end: %q", body(res.msg))
	}
	if res := h.p.remove(ctx, guild, 2); res.ephemeral || !strings.Contains(body(res.msg), "from spot 2.") {
		t.Errorf("remove 2: %q (ephemeral %v)", body(res.msg), res.ephemeral)
	}
	if res := h.p.showQueue(ctx, guild, 1); !strings.Contains((*res.msg.Embeds)[0].Footer.Text, "1 song waiting") {
		t.Errorf("showQueue footer = %q", (*res.msg.Embeds)[0].Footer.Text)
	}
}

func TestClear(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	if res := h.p.clear(ctx, guild); !res.ephemeral || !strings.Contains(body(res.msg), "already empty") {
		t.Errorf("empty queue: %q", body(res.msg))
	}
	for range 3 { // one playing, two waiting
		h.p.play(ctx, req(alice), hbfs)
	}
	if res := h.p.clear(ctx, guild); res.ephemeral || !strings.Contains(body(res.msg), "Cleared 2 songs") {
		t.Errorf("clear: %q (ephemeral %v)", body(res.msg), res.ephemeral)
	}
	now, q, err := h.p.workers.get(guild).Queue(ctx)
	if err != nil || now == nil || len(q) != 0 {
		t.Errorf("after clear: playing %v, %d waiting, err %v; want playing, 0 waiting", now != nil, len(q), err)
	}
}

// reverse is a deterministic /shuffle order: it reverses the queue.
func reverse(n int, swap func(i, j int)) {
	for i := range n / 2 {
		swap(i, n-1-i)
	}
}

func TestShuffle(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	if res := h.p.shuffle(ctx, guild); !res.ephemeral || !strings.Contains(body(res.msg), "queue is empty") {
		t.Errorf("empty queue: %q", body(res.msg))
	}
	h.p.play(ctx, req(alice), hbfs) // playing
	h.p.play(ctx, req(alice), hbfs)
	if res := h.p.shuffle(ctx, guild); !res.ephemeral || !strings.Contains(body(res.msg), "only one song") {
		t.Errorf("one song: %q", body(res.msg))
	}
	for range 2 {
		h.p.play(ctx, req(alice), hbfs)
	}
	w := h.p.workers.get(guild)
	_, before, _ := w.Queue(ctx)
	if res := h.p.shuffle(ctx, guild); res.ephemeral || !strings.Contains(body(res.msg), "Shuffled 3 songs") {
		t.Errorf("shuffle: %q (ephemeral %v)", body(res.msg), res.ephemeral)
	}
	_, after, err := w.Queue(ctx)
	if err != nil || len(after) != 3 || after[0].ID != before[2].ID || after[2].ID != before[0].ID {
		t.Errorf("after shuffle: %v, err %v; want %v reversed", after, err, before)
	}
}
