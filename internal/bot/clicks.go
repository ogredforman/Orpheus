package bot

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
)

// Replies that mean the button or menu belongs to something already gone.
const (
	goneText    = "That button doesn't work anymore."
	expiredText = "This choice has expired. Use /play again to search."
	failedText  = "Discord didn't accept the reply."
)

// clickOutcome classifies a button or menu press by the refusal it got ("" when it worked).
func clickOutcome(why string) string {
	switch why {
	case "":
		return "done"
	case goneText, expiredText, staleText:
		return "stale"
	case failedText:
		return "failed"
	}
	return "refused"
}

// refusal is the text of an error reply, or "" for any other reply.
func refusal(embeds []discord.Embed) string {
	if len(embeds) == 1 && embeds[0].Color == colorError {
		return embeds[0].Description
	}
	return ""
}

// updateRefusal is refusal for an edit, which may leave the embeds unchanged.
func updateRefusal(m discord.MessageUpdate) string {
	if m.Embeds == nil {
		return ""
	}
	return refusal(*m.Embeds)
}

// logClick logs a button or menu press and how it ended. User IDs only, never message content.
func (p *plays) logClick(e *events.ComponentInteractionCreate, why string) {
	var guild any
	if e.GuildID() != nil {
		guild = *e.GuildID()
	}
	p.log.Info("Button or menu used.", "guild", guild, "user", e.User().ID, "custom_id", e.Data.CustomID(),
		"outcome", clickOutcome(why), "why", why)
}

// acked reports whether Discord accepted a press's acknowledgement, logging the press when it didn't.
func (p *plays) acked(e *events.ComponentInteractionCreate, err error) bool {
	if err == nil {
		return true
	}
	p.logClick(e, failedText)
	p.respond(err)
	return false
}

// refuse answers a press privately with text and logs it.
func (p *plays) refuse(e *events.ComponentInteractionCreate, text string) {
	p.logClick(e, text)
	p.respond(e.CreateMessage(ephemeral(colorError, text)))
}

// private answers a press with m and logs it; the shared checks (gate, allowed) reply through it.
func (p *plays) private(e *events.ComponentInteractionCreate) func(discord.MessageCreate) error {
	return func(m discord.MessageCreate) error {
		p.logClick(e, refusal(m.Embeds))
		return e.CreateMessage(m)
	}
}
