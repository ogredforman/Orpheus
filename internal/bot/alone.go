package bot

import (
	"iter"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
)

// alone reports whether channel has no non-bot users among states.
func alone(states iter.Seq[discord.VoiceState], channel snowflake.ID, isBot func(snowflake.ID) bool) bool {
	for s := range states {
		if s.ChannelID != nil && *s.ChannelID == channel && !isBot(s.UserID) {
			return false
		}
	}
	return true
}

// onVoiceState tells the guild's worker whether the bot's voice channel has emptied of humans
// or gained one back, so the alone-timeout runs (SPEC §7.4 step 7). self is the bot's user ID.
func onVoiceState(e *events.GuildVoiceStateUpdate, ws *workers, self snowflake.ID) {
	c := e.Client().Caches
	g := e.VoiceState.GuildID
	me, ok := c.VoiceState(g, self)
	if !ok || me.ChannelID == nil {
		return
	}
	isBot := func(id snowflake.ID) bool {
		m, ok := c.Member(g, id)
		return id == self || ok && m.User.Bot // uncached users count as human: never leave on a listener
	}
	ws.setAlone(g, alone(c.VoiceStates(g), *me.ChannelID, isBot))
}

// setAlone passes alone to guildID's worker, if it has one, without blocking the caller: the
// worker may be busy (e.g. joining voice). Sends are serialized per guild and the latest value wins.
func (ws *workers) setAlone(guildID snowflake.ID, alone bool) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w, ok := ws.m[guildID]
	if !ok || ws.alone[guildID] == alone {
		return
	}
	if ws.alone == nil {
		ws.alone, ws.sending = map[snowflake.ID]bool{}, map[snowflake.ID]bool{}
	}
	ws.alone[guildID] = alone
	if ws.sending[guildID] {
		return // the running sender picks up the new value
	}
	ws.sending[guildID] = true
	go func() {
		for {
			ws.mu.Lock()
			a := ws.alone[guildID]
			ws.mu.Unlock()
			_ = w.SetAlone(ws.ctx, a) // only fails once the worker or bot is stopping
			ws.mu.Lock()
			if ws.alone[guildID] == a {
				ws.sending[guildID] = false
				ws.mu.Unlock()
				return
			}
			ws.mu.Unlock()
		}
	}()
}
