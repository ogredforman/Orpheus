package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/player"
)

// npPrefix is the custom ID prefix of now-playing buttons: np:<action>.
const npPrefix = "np:"

// controls are the playback controls by slash-command name, which is also the np: button suffix.
var controls = map[string]struct {
	do   func(*player.Worker, context.Context) error
	done string // the public confirmation of a slash command
}{
	"pause":  {(*player.Worker).Pause, "Paused."},
	"resume": {(*player.Worker).Resume, "Resumed."},
	"skip":   {(*player.Worker).Skip, "Skipped."},
	"stop":   {(*player.Worker).Stop, "Stopped the music, cleared the queue, and left the voice channel."},
}

// controlCheck returns the caller's error, or "" when they may control playback: only people
// in the bot's voice channel can (SPEC §8 Commands).
func controlCheck(userCh, botCh *snowflake.ID) string {
	if botCh == nil {
		return "I'm not playing anything right now. Use /play to start."
	}
	if userCh == nil || *userCh != *botCh {
		return fmt.Sprintf("Join <#%s> to control the music.", botCh)
	}
	return ""
}

// control runs the named control on guild's player and returns its confirmation, or an
// ephemeral note when it couldn't.
func (p *plays) control(ctx context.Context, guild snowflake.ID, name string) reply {
	c, ok := controls[name]
	if !ok {
		return note("That control doesn't exist.")
	}
	err := c.do(p.workers.get(guild), ctx)
	switch {
	case errors.Is(err, player.ErrNotPlaying):
		return note("Nothing is playing right now.")
	case err != nil:
		p.log.Warn("A playback control failed.", "guild", guild, "control", name, "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	text := c.done
	return reply{msg: discord.MessageUpdate{Content: &text}}
}

// allowed answers the caller ephemerally and reports false when controlCheck refuses them.
func (p *plays) allowed(e *events.GenericEvent, guild, user, bot snowflake.ID, answer func(discord.MessageCreate) error) bool {
	msg := controlCheck(voiceChannel(e, guild, user), voiceChannel(e, guild, bot))
	if msg != "" {
		p.respond(answer(discord.MessageCreate{Content: msg, Flags: discord.MessageFlagEphemeral}))
	}
	return msg == ""
}

// onControl answers /pause, /resume, /skip, and /stop.
func (p *plays) onControl(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
	if !p.allowed(e.GenericEvent, g, e.User().ID, e.ApplicationID(), func(m discord.MessageCreate) error { return e.CreateMessage(m) }) {
		return
	}
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	name := e.Data.CommandName()
	p.background(func(ctx context.Context) {
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), p.control(ctx, g, name))
	})
}

// onButton answers a now-playing button. On success the player's event updates the message.
func (p *plays) onButton(e *events.ComponentInteractionCreate) {
	name := strings.TrimPrefix(e.Data.CustomID(), npPrefix)
	ephemeral := func(m discord.MessageCreate) error { return e.CreateMessage(m) }
	if _, ok := controls[name]; !ok || e.GuildID() == nil {
		p.respond(ephemeral(discord.MessageCreate{Content: "That button doesn't work anymore.", Flags: discord.MessageFlagEphemeral}))
		return
	}
	g := *e.GuildID()
	if !p.allowed(e.GenericEvent, g, e.User().ID, e.ApplicationID(), ephemeral) {
		return
	}
	if err := e.DeferUpdateMessage(); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		if res := p.control(ctx, g, name); res.ephemeral {
			_, err := e.Client().Rest.CreateFollowupMessage(e.ApplicationID(), e.Token(), discord.MessageCreate{Content: *res.msg.Content, Flags: discord.MessageFlagEphemeral})
			p.respond(err)
		}
	})
}

// answer fills a deferred command reply: an edit, or for an ephemeral note, deleting the
// public "thinking" reply and sending the note privately.
func (p *plays) answer(r rest.Rest, appID snowflake.ID, token string, res reply) {
	if res.ephemeral {
		p.respond(r.DeleteInteractionResponse(appID, token))
		_, err := r.CreateFollowupMessage(appID, token, discord.MessageCreate{Content: *res.msg.Content, Flags: discord.MessageFlagEphemeral})
		p.respond(err)
		return
	}
	p.respondMsg(r.UpdateInteractionResponse(appID, token, res.msg))
}
