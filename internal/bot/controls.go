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

// voiceNeed is where a caller must be for a command, button, or menu (SPEC §8 Commands).
type voiceNeed int

const (
	voiceNone voiceNeed = iota // read-only or settings: anyone
	voiceJoin                  // starts playback: in a voice channel, the bot's if it's in one
	voiceSame                  // changes playback or the queue: in the bot's voice channel
)

// commandVoice is the voiceNeed of slash command name (sub is its subcommand, "" if none).
func commandVoice(name, sub string) voiceNeed {
	switch {
	case name == "play":
		return voiceJoin
	case controls[name].do != nil, name == "queue" && sub != "show", name == "shuffle", name == "loop":
		return voiceSame
	}
	return voiceNone
}

// componentVoice is the voiceNeed of a button or menu by custom ID; paging is read-only.
func componentVoice(id string) voiceNeed {
	switch {
	case strings.HasPrefix(id, pickPrefix), id == historyPickID:
		return voiceJoin
	case strings.HasPrefix(id, npPrefix), strings.HasPrefix(id, altPrefix), strings.HasPrefix(id, altPickPrefix):
		return voiceSame
	}
	// A new button or menu prefix lands here silently: add it above and to TestVoiceCheck's comps.
	return voiceNone
}

// voiceCheck returns the caller's error, or "" when they are where need asks (SPEC §7.2 step 1).
func voiceCheck(need voiceNeed, userCh, botCh *snowflake.ID) string {
	switch {
	case need == voiceNone:
		return ""
	case need == voiceSame && botCh == nil:
		return "I'm not playing anything right now. Use /play to start."
	case need == voiceJoin && userCh == nil:
		return "Join a voice channel first, then use /play."
	case botCh != nil && (userCh == nil || *userCh != *botCh):
		if need == voiceJoin {
			return fmt.Sprintf("I'm already playing in <#%s>. Join that channel to add songs.", botCh)
		}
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
	return reply{msg: textMsg(colorSuccess, c.done)}
}

// loopModes are /loop's choices: the player mode and the public confirmation.
var loopModes = map[string]struct {
	mode player.LoopMode
	done string
}{
	"off":   {player.LoopOff, "Loop is off. The queue plays once."},
	"track": {player.LoopTrack, "Looping this song. /skip moves on to the next song and loops that one."},
	"queue": {player.LoopQueue, "Looping the queue. Each song goes to the back when it ends."},
}

// loop runs /loop with the chosen mode on guild's player.
func (p *plays) loop(ctx context.Context, guild snowflake.ID, choice string) reply {
	m, ok := loopModes[choice]
	if !ok {
		return note("That loop mode doesn't exist.")
	}
	err := p.workers.get(guild).SetLoop(ctx, m.mode)
	switch {
	case errors.Is(err, player.ErrNotPlaying):
		return note("Nothing is playing right now. Use /play first, then /loop.")
	case err != nil:
		p.log.Warn("A playback control failed.", "guild", guild, "control", "loop", "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	return reply{msg: textMsg(colorSuccess, m.done)}
}

// onLoop answers /loop.
func (p *plays) onLoop(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
	choice := e.SlashCommandInteractionData().String("mode")
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), p.loop(ctx, g, choice))
	})
}

// inChannel answers the caller ephemerally and reports false when voiceCheck refuses them. Run's
// listeners call it for every command and component, after gate and before routing.
func (p *plays) inChannel(e *events.GenericEvent, guild *snowflake.ID, user, bot snowflake.ID, need voiceNeed, answer func(discord.MessageCreate) error) bool {
	if need == voiceNone || guild == nil { // the handlers refuse guild-less interactions
		return true
	}
	msg := voiceCheck(need, voiceChannel(e, *guild, user), voiceChannel(e, *guild, bot))
	if msg != "" {
		p.respond(answer(ephemeral(colorError, msg)))
	}
	return msg == ""
}

// onControl answers /pause, /resume, /skip, and /stop.
func (p *plays) onControl(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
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
	if _, ok := controls[name]; !ok || e.GuildID() == nil {
		p.refuse(e, goneText)
		return
	}
	g := *e.GuildID()
	if !p.acked(e, e.DeferUpdateMessage()) {
		return
	}
	p.background(func(ctx context.Context) {
		res := p.control(ctx, g, name)
		p.logClick(e, updateRefusal(res.msg))
		if res.ephemeral {
			_, err := e.Client().Rest.CreateFollowupMessage(e.ApplicationID(), e.Token(), followup(res.msg))
			p.respond(err)
		}
	})
}

// answer fills a deferred command reply: an edit, or for an ephemeral note, deleting the
// public "thinking" reply and sending the note privately.
func (p *plays) answer(r rest.Rest, appID snowflake.ID, token string, res reply) {
	if res.ephemeral {
		p.respond(r.DeleteInteractionResponse(appID, token))
		_, err := r.CreateFollowupMessage(appID, token, followup(res.msg))
		p.respond(err)
		return
	}
	p.respondMsg(r.UpdateInteractionResponse(appID, token, res.msg))
}
