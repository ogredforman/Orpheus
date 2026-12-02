package bot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/search"
)

const textCh = snowflake.ID(50)

func npEvent(k player.EventKind, title string) player.Event {
	return player.Event{GuildID: guild, Kind: k, Entry: player.QueueEntry{
		Track:       search.Track{Title: title, Artist: "Artist", Duration: 225 * time.Second, Audio: search.AudioRef{URL: "https://yt/" + title}},
		RequestedBy: alice,
	}}
}

func buttonIDs(m discord.MessageCreate) []string {
	var ids []string
	for _, row := range m.Components {
		for _, c := range row.(discord.ActionRowComponent).Components {
			ids = append(ids, c.(discord.ButtonComponent).CustomID)
		}
	}
	return ids
}

func TestNPMessage(t *testing.T) {
	playing := npMessage(npEvent(player.EventStarted, "Song"))
	e := playing.Embeds[0]
	if e.Author.Name != "Now playing" || e.Title != "Song" || e.URL != "https://yt/Song" {
		t.Errorf("playing embed = %q %q %q", e.Author.Name, e.Title, e.URL)
	}
	upd := discord.MessageUpdate{Embeds: &playing.Embeds}
	for name, want := range map[string]string{"Artist": "Artist", "Length": "3:45", "Requested by": "<@100>"} {
		if got := field(upd, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if got := buttonIDs(playing); !slices.Equal(got, []string{"np:pause", "np:skip", "np:stop"}) {
		t.Errorf("playing buttons = %v", got)
	}
	if e.Thumbnail != nil {
		t.Errorf("thumbnail without a catalog match = %+v, want none", e.Thumbnail)
	}
	ce := npEvent(player.EventStarted, "Song")
	ce.Entry.Track.Catalog = &search.CatalogTrack{ID: "1", Cover: "https://cdn/c.jpg"}
	if th := npMessage(ce).Embeds[0].Thumbnail; th == nil || th.URL != "https://cdn/c.jpg" {
		t.Errorf("thumbnail = %+v, want the cover", th)
	}

	pe := npEvent(player.EventPaused, "Song")
	pe.Position = 83*time.Second + 400*time.Millisecond
	paused := npMessage(pe)
	if got := field(discord.MessageUpdate{Embeds: &paused.Embeds}, "Paused at"); got != "1:23 / 3:45" {
		t.Errorf("Paused at = %q", got)
	}
	if got := buttonIDs(paused); !slices.Equal(got, []string{"np:resume", "np:skip", "np:stop"}) {
		t.Errorf("paused buttons = %v", got)
	}

	if got := field(upd, "Loop"); got != "" {
		t.Errorf("Loop with the loop off = %q, want no field", got)
	}
	le := npEvent(player.EventLoop, "Song") // a loop change while paused keeps the paused view
	le.Loop, le.Paused = player.LoopTrack, true
	looped := npMessage(le)
	lu := discord.MessageUpdate{Embeds: &looped.Embeds}
	if got := field(lu, "Loop"); got != "This song" {
		t.Errorf("Loop = %q, want This song", got)
	}
	if looped.Embeds[0].Author.Name != "Paused" {
		t.Errorf("looped while paused state = %q, want Paused", looped.Embeds[0].Author.Name)
	}

	left := npEvent(player.EventLeft, "Song")
	left.Err = player.ErrIdle
	for _, tt := range []struct {
		e    player.Event
		want string
	}{
		{player.Event{Kind: player.EventFinished}, "The queue is empty. Use /play to add a song."},
		{left, "Left the voice channel because nothing was playing."},
	} {
		m := npMessage(tt.e)
		if len(m.Embeds) != 1 || m.Embeds[0].Description != tt.want || m.Content != "" || len(m.Components) != 0 || m.Components == nil {
			t.Errorf("message = %+v; want one embed %q with buttons cleared", m, tt.want)
		}
	}
}

// npHarness records the now-playing posts and edits; spawned work waits in pending.
type npHarness struct {
	n       *nowPlaying
	pending []func()
	calls   []string // "post <ch>: <title or content>" / "edit <msg>: ..." / "delete <msg>"
	editErr error
	postErr error
	clock   *clock.Fake
	nextID  snowflake.ID
}

func describe(content string, embeds []discord.Embed) string {
	if len(embeds) > 0 && embeds[0].Author == nil {
		return embeds[0].Description
	}
	if len(embeds) > 0 {
		return embeds[0].Author.Name + " " + embeds[0].Title
	}
	return content
}

func newNP() *npHarness {
	h := &npHarness{nextID: 900, clock: clock.NewFake(time.Unix(0, 0))}
	h.n = &nowPlaying{
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		clock: h.clock,
		spawn: func(f func()) { h.pending = append(h.pending, f) },
		post: func(ch snowflake.ID, m discord.MessageCreate) (snowflake.ID, error) {
			if h.postErr != nil {
				return 0, h.postErr
			}
			h.nextID++
			h.calls = append(h.calls, "post "+ch.String()+": "+describe(m.Content, m.Embeds))
			return h.nextID, nil
		},
		del: func(_, id snowflake.ID) error {
			h.calls = append(h.calls, "delete "+id.String())
			return nil
		},
		edit: func(_, id snowflake.ID, m discord.MessageUpdate) error {
			h.calls = append(h.calls, "edit "+id.String()+": "+describe(*m.Content, *m.Embeds))
			return h.editErr
		},
	}
	h.n.setChannel(guild, textCh)
	return h
}

func (h *npHarness) runAll() {
	for len(h.pending) > 0 {
		f := h.pending[0]
		h.pending = h.pending[1:]
		f()
	}
}

func TestNowPlayingFlush(t *testing.T) {
	h := newNP()
	h.n.onEvent(npEvent(player.EventStarted, "One"))
	h.runAll()
	h.n.onEvent(npEvent(player.EventPaused, "One"))
	h.n.onEvent(npEvent(player.EventStarted, "Two")) // supersedes the pause before it is shown
	h.runAll()
	h.editErr = errors.New("unknown message")
	h.n.onEvent(npEvent(player.EventStarted, "Three")) // edit fails: post a new one
	h.runAll()
	h.editErr = nil
	skipped := npEvent(player.EventSkipped, "Three")
	skipped.Err = errors.New("yt-dlp: exit status 1")
	h.n.onEvent(skipped)
	left := npEvent(player.EventLeft, "Three")
	left.Err = player.ErrUserStopped
	h.n.onEvent(left)
	h.runAll()
	h.n.onEvent(npEvent(player.EventStarted, "Four")) // a new session posts a fresh message
	h.runAll()
	h.n.onEvent(left) // a stop superseded by a quick /play keeps the message
	h.n.onEvent(npEvent(player.EventStarted, "Five"))
	h.runAll()

	want := []string{
		"post 50: Now playing One",
		"edit 901: Now playing Two",
		"edit 901: Now playing Three",
		"post 50: Now playing Three",
		`post 50: Skipped "Three": I couldn't play its audio.`,
		"edit 902: Stopped playback and cleared the queue.",
		"post 50: Now playing Four",
		"edit 904: Now playing Five",
	}
	if !slices.Equal(h.calls, want) {
		t.Errorf("calls =\n%q\nwant\n%q", h.calls, want)
	}
}

func TestNowPlayingRecoversPanic(t *testing.T) {
	h := newNP()
	h.n.post = func(snowflake.ID, discord.MessageCreate) (snowflake.ID, error) { panic("boom") }
	h.n.onEvent(npEvent(player.EventStarted, "One"))
	h.runAll() // must not panic
}

// TestNowPlayingAfterSkip drives a real worker (PLAN 3.3): a skip, by /skip or the Skip button
// (both run plays.control), edits the now-playing message to the next song.
func TestNowPlayingAfterSkip(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	np := newNP()
	np.n.spawn = func(f func()) { f() } // on the worker goroutine; each control returns after it
	h.p.workers.deps.OnEvent = np.n.onEvent
	ctx := context.Background()
	h.p.play(ctx, req(alice), hbfs)
	h.p.play(ctx, req(alice), hbfs)
	if res := h.p.control(ctx, guild, "skip"); res.ephemeral {
		t.Fatalf("skip = %q", body(res.msg))
	}
	want := []string{
		"post 50: Now playing Harder, Better, Faster, Stronger",
		"edit 901: Now playing Harder, Better, Faster, Stronger", // the second entry
	}
	if !slices.Equal(np.calls, want) {
		t.Errorf("calls =\n%q\nwant\n%q", np.calls, want)
	}
}

func TestNowPlayingBump(t *testing.T) {
	const other = snowflake.ID(51)
	for _, tt := range []struct {
		name string
		act  func(h *npHarness)
		want []string // calls after the message 901 was posted
	}{
		{"moves to the bottom", func(h *npHarness) {
			h.n.onMessage(guild, textCh, 1000)
			h.clock.Advance(bumpDelay)
		}, []string{"post 50: Now playing One", "delete 901"}},
		{"waits for a quiet channel", func(h *npHarness) {
			h.n.onMessage(guild, textCh, 1000)
			h.clock.Advance(bumpDelay - time.Second)
			h.n.onMessage(guild, textCh, 1001)
			h.clock.Advance(bumpDelay - time.Second)
			h.runAll()
			h.calls = append(h.calls, "|")
			h.clock.Advance(time.Second)
		}, []string{"|", "post 50: Now playing One", "delete 901"}},
		{"shows the latest state", func(h *npHarness) {
			h.n.onMessage(guild, textCh, 1000)
			h.n.onEvent(npEvent(player.EventPaused, "One"))
			h.clock.Advance(bumpDelay)
			h.runAll()
			h.n.onEvent(npEvent(player.EventPaused, "One")) // a new event still edits the new message
		}, []string{"edit 901: Paused One", "post 50: Paused One", "delete 901", "edit 902: Paused One"}},
		{"leaving before the bump", func(h *npHarness) {
			h.n.onMessage(guild, textCh, 1000)
			left := npEvent(player.EventLeft, "One")
			left.Err = player.ErrIdle
			h.n.onEvent(left)
			h.clock.Advance(bumpDelay)
			h.runAll()
			h.n.onEvent(npEvent(player.EventStarted, "Two")) // the next session posts a fresh message
		}, []string{"edit 901: Left the voice channel because nothing was playing.", "post 50: Now playing Two"}},
		{"another channel", func(h *npHarness) {
			h.n.onMessage(guild, other, 1000)
			h.clock.Advance(bumpDelay)
		}, nil},
		{"its own or an older message", func(h *npHarness) {
			h.n.onMessage(guild, textCh, 901)
			h.n.onMessage(guild, textCh, 900)
			h.clock.Advance(bumpDelay)
		}, nil},
		{"another guild", func(h *npHarness) {
			h.n.onMessage(guild+1, textCh, 1000)
			h.clock.Advance(bumpDelay)
		}, nil},
		{"post fails", func(h *npHarness) {
			h.postErr = errors.New("rate limited")
			h.n.onMessage(guild, textCh, 1000)
			h.clock.Advance(bumpDelay)
		}, nil},
		{"after leaving", func(h *npHarness) {
			h.n.onMessage(guild, textCh, 1000)
			left := npEvent(player.EventLeft, "One")
			left.Err = player.ErrIdle
			h.n.onEvent(left)
			h.runAll()
			h.calls = nil
			h.clock.Advance(bumpDelay)
			h.n.onMessage(guild, textCh, 1001)
			h.clock.Advance(bumpDelay)
		}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newNP()
			h.n.onEvent(npEvent(player.EventStarted, "One"))
			h.runAll()
			h.calls = nil
			tt.act(h)
			h.runAll()
			if !slices.Equal(h.calls, tt.want) {
				t.Errorf("calls = %q, want %q", h.calls, tt.want)
			}
		})
	}
}
