package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
)

// bumpDelay is how long the channel must be quiet before the now-playing message is moved back
// to the bottom, so a busy chat costs one re-post instead of one per message.
const bumpDelay = 3 * time.Second

// nowPlaying keeps one now-playing message per guild (SPEC §11), edited on each player event
// instead of re-posted, kept at the bottom of its channel, and posts "Skipped" notices
// (SPEC §7.4 step 4).
type nowPlaying struct {
	post  func(channel snowflake.ID, m discord.MessageCreate) (snowflake.ID, error)
	edit  func(channel, msg snowflake.ID, m discord.MessageUpdate) error
	del   func(channel, msg snowflake.ID) error
	clock clock.Clock
	log   *slog.Logger
	spawn func(func()) // runs Discord calls off the worker goroutine; nil = go

	wg sync.WaitGroup // spawned Discord calls, so shutdown can wait for them

	mu sync.Mutex
	m  map[snowflake.ID]*npGuild
}

// npGuild is one guild's now-playing message. mu (nowPlaying's) guards channel, seq, latest,
// and bumpTimer; flush guards shown and is held while talking to Discord, so a guild's posts and
// edits never overlap. msgChannel and msg are written holding both, so either one is enough to
// read them.
type npGuild struct {
	channel   snowflake.ID // where /play was last used; a new message goes here
	seq       uint64       // bumped on every event
	latest    player.Event
	bumpTimer clock.Timer // pending move to the bottom; nil when none

	flush           sync.Mutex
	shown           uint64       // seq of the state on screen
	msgChannel, msg snowflake.ID // the message; msg 0 when there is none
}

// guild returns guildID's state; n.mu must be held.
func (n *nowPlaying) guild(guildID snowflake.ID) *npGuild {
	if n.m == nil {
		n.m = map[snowflake.ID]*npGuild{}
	}
	g, ok := n.m[guildID]
	if !ok {
		g = &npGuild{}
		n.m[guildID] = g
	}
	return g
}

// setChannel records the text channel guildID's next new message goes to.
func (n *nowPlaying) setChannel(guildID, channel snowflake.ID) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.guild(guildID).channel = channel
}

// onEvent is player.Deps.OnEvent. It runs on the worker goroutine and must not block, so it only
// records the event; Discord calls happen in a spawned goroutine.
func (n *nowPlaying) onEvent(e player.Event) {
	n.mu.Lock()
	g := n.guild(e.GuildID)
	if e.Kind == player.EventSkipped {
		ch := g.channel
		n.mu.Unlock()
		// The worker logs the cause; it can be a tool's raw error, so users get a plain reason.
		text := fmt.Sprintf("Skipped %q: I couldn't play its audio.", or(e.Entry.Track.Title, "Unknown song"))
		n.run(func() {
			if ch != 0 {
				_, err := n.post(ch, textCreate(colorError, text))
				n.warn("post a skipped notice", err)
			}
		})
		return
	}
	g.seq++
	g.latest = e
	n.mu.Unlock()
	n.run(func() { n.flush(g) })
}

// flush shows g's latest event, unless a newer flush already did. It edits the message, or posts
// a new one when there's none or the edit failed (e.g. someone deleted it). After the bot left
// voice it forgets the message, so the next session posts a fresh one.
func (n *nowPlaying) flush(g *npGuild) {
	g.flush.Lock()
	defer g.flush.Unlock()
	n.mu.Lock()
	seq, e, ch := g.seq, g.latest, g.channel
	n.mu.Unlock()
	if seq == g.shown {
		return
	}
	g.shown = seq
	m := npMessage(e)
	edited := false
	if g.msg != 0 {
		err := n.edit(g.msgChannel, g.msg, discord.MessageUpdate{Content: &m.Content, Embeds: &m.Embeds, Components: &m.Components})
		n.warn("edit the now-playing message", err)
		edited = err == nil
	}
	if !edited && ch != 0 {
		id, err := n.post(ch, m)
		n.warn("post the now-playing message", err)
		if err == nil {
			n.setMsg(g, ch, id)
		}
	}
	if e.Kind == player.EventLeft {
		n.setMsg(g, g.msgChannel, 0)
	}
}

// setMsg records g's message; g.flush must be held.
func (n *nowPlaying) setMsg(g *npGuild, channel, msg snowflake.ID) {
	n.mu.Lock()
	defer n.mu.Unlock()
	g.msgChannel, g.msg = channel, msg
}

// onMessage is told about every message posted in a guild. A message below the now-playing
// message (re)starts the bumpDelay countdown to move it back to the bottom. Snowflake IDs grow
// with time, so a late event for an older message (or its own) is ignored.
func (n *nowPlaying) onMessage(guildID, channel, msg snowflake.ID) {
	n.mu.Lock()
	defer n.mu.Unlock()
	g, ok := n.m[guildID]
	if !ok || g.msg == 0 || g.msgChannel != channel || msg <= g.msg {
		return
	}
	if g.bumpTimer != nil {
		g.bumpTimer.Stop()
	}
	g.bumpTimer = n.clock.AfterFunc(bumpDelay, func() { n.run(func() { n.bump(g) }) })
}

// bump re-posts g's message at the bottom of its channel, then deletes the old one. If the post
// fails, the old message stays.
func (n *nowPlaying) bump(g *npGuild) {
	g.flush.Lock()
	defer g.flush.Unlock()
	n.mu.Lock()
	seq, e, ch, old := g.seq, g.latest, g.msgChannel, g.msg
	n.mu.Unlock()
	if old == 0 || e.Kind == player.EventLeft { // leaving: flush shows it and forgets the message
		return
	}
	id, err := n.post(ch, npMessage(e))
	n.warn("move the now-playing message to the bottom", err)
	if err != nil {
		return
	}
	g.shown = seq
	n.setMsg(g, ch, id)
	n.warn("delete the old now-playing message", n.del(ch, old))
}

func (n *nowPlaying) run(f func()) {
	safe := func() {
		defer func() {
			if v := recover(); v != nil {
				n.log.Error("Updating the now-playing message crashed.", "panic", v, "stack", string(debug.Stack()))
			}
		}()
		f()
	}
	if n.spawn != nil {
		n.spawn(safe)
		return
	}
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		safe()
	}()
}

// wait blocks until every spawned Discord call has returned or ctx is done.
func (n *nowPlaying) wait(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		n.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (n *nowPlaying) warn(what string, err error) {
	if err != nil {
		n.log.Warn("Could not "+what+".", "error", err)
	}
}

// npMessage is the now-playing message for e (SPEC §11): the song with Pause/Resume, Skip, and
// Stop buttons; a note when the queue ran out; or why the bot left.
func npMessage(e player.Event) discord.MessageCreate {
	switch e.Kind {
	case player.EventFinished:
		return npText(colorDefault, "The queue is empty. Use /play to add a song.")
	case player.EventLeft:
		color := colorDefault
		if errors.Is(e.Err, player.ErrVoiceLost) || errors.Is(e.Err, player.ErrCrashed) {
			color = colorError
		}
		return npText(color, sentence(e.Err.Error()))
	}
	t := e.Entry.Track
	paused := e.Paused || e.Kind == player.EventPaused
	yes := true
	fields := []discord.EmbedField{{Name: "Artist", Value: or(t.Artist, "Unknown"), Inline: &yes}}
	// shortcut: no live progress (the message is edited only on events), so the length shows
	// where playback is only while paused; add a progress timer if users ask for one.
	switch length := clockTime(t.Duration); {
	case paused:
		at := clockTime(e.Position.Truncate(time.Second))
		if t.Duration > 0 {
			at += " / " + length
		}
		fields = append(fields, discord.EmbedField{Name: "Paused at", Value: at, Inline: &yes})
	case t.Duration > 0:
		fields = append(fields, discord.EmbedField{Name: "Length", Value: length, Inline: &yes})
	}
	fields = append(fields, discord.EmbedField{Name: "Requested by", Value: "<@" + e.Entry.RequestedBy.String() + ">", Inline: &yes})
	switch e.Loop {
	case player.LoopTrack:
		fields = append(fields, discord.EmbedField{Name: "Loop", Value: "This song", Inline: &yes})
	case player.LoopQueue:
		fields = append(fields, discord.EmbedField{Name: "Loop", Value: "The whole queue", Inline: &yes})
	}

	state, toggle := "Now playing", discord.NewSecondaryButton("Pause", npPrefix+"pause")
	if paused {
		state, toggle = "Paused", discord.NewPrimaryButton("Resume", npPrefix+"resume")
	}
	return discord.MessageCreate{
		Embeds: []discord.Embed{{
			Color:  colorDefault,
			Author: &discord.EmbedAuthor{Name: state},
			Title:  or(t.Title, "Unknown song"), URL: t.Audio.URL, Fields: fields,
			Thumbnail: cover(t),
		}},
		Components: []discord.LayoutComponent{discord.NewActionRow(
			toggle,
			discord.NewSecondaryButton("Skip", npPrefix+"skip"),
			discord.NewDangerButton("Stop", npPrefix+"stop"),
		)},
	}
}

// npText is a one-line now-playing message with the buttons cleared.
func npText(color int, text string) discord.MessageCreate {
	m := textCreate(color, text)
	m.Components = []discord.LayoutComponent{}
	return m
}

// sentence capitalizes s and ends it with a period.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:] + "."
}
