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

	"github.com/ogredforman/Orpheus/internal/player"
)

// nowPlaying keeps one now-playing message per guild (SPEC §11), edited on each player event
// instead of re-posted, and posts "Skipped" notices (SPEC §7.4 step 4).
type nowPlaying struct {
	post  func(channel snowflake.ID, m discord.MessageCreate) (snowflake.ID, error)
	edit  func(channel, msg snowflake.ID, m discord.MessageUpdate) error
	log   *slog.Logger
	spawn func(func()) // runs Discord calls off the worker goroutine; nil = go

	wg sync.WaitGroup // spawned Discord calls, so shutdown can wait for them

	mu sync.Mutex
	m  map[snowflake.ID]*npGuild
}

// npGuild is one guild's now-playing message. mu (nowPlaying's) guards channel, seq, and
// latest; flush guards the rest and is held while talking to Discord, so a guild's posts and
// edits never overlap.
type npGuild struct {
	channel snowflake.ID // where /play was last used; a new message goes here
	seq     uint64       // bumped on every event
	latest  player.Event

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
				_, err := n.post(ch, discord.MessageCreate{Embeds: []discord.Embed{{Description: text, Color: colorError}}})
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
			g.msgChannel, g.msg = ch, id
		}
	}
	if e.Kind == player.EventLeft {
		g.msg = 0
	}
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
	paused := e.Kind == player.EventPaused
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

	state, toggle := "Now playing", discord.NewSecondaryButton("Pause", npPrefix+"pause")
	if paused {
		state, toggle = "Paused", discord.NewPrimaryButton("Resume", npPrefix+"resume")
	}
	return discord.MessageCreate{
		Embeds: []discord.Embed{{
			Color:  colorDefault,
			Author: &discord.EmbedAuthor{Name: state},
			Title:  or(t.Title, "Unknown song"), URL: t.Audio.URL, Fields: fields,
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
	return discord.MessageCreate{Embeds: []discord.Embed{{Description: text, Color: color}}, Components: []discord.LayoutComponent{}}
}

// sentence capitalizes s and ends it with a period.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:] + "."
}
