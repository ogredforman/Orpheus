package bot

import "github.com/disgoorg/disgo/discord"

// Embed colors (SPEC §11): purple by default, red for errors, green for success.
const (
	colorDefault = 0x9B59B6
	colorError   = 0xED4245
	colorSuccess = 0x57F287
)

// textMsg is a one-line reply as a colored embed. The empty Content clears any old text when
// it edits a message.
func textMsg(color int, text string) discord.MessageUpdate {
	empty := ""
	return discord.MessageUpdate{Content: &empty, Embeds: &[]discord.Embed{{Description: text, Color: color}}}
}

// textCreate is a new one-line message as a colored embed.
func textCreate(color int, text string) discord.MessageCreate {
	return discord.MessageCreate{Embeds: []discord.Embed{{Description: text, Color: color}}}
}

// ephemeral is a private one-line answer to the caller, as a colored embed.
func ephemeral(color int, text string) discord.MessageCreate {
	m := textCreate(color, text)
	m.Flags = discord.MessageFlagEphemeral
	return m
}

// followup sends reply message m privately, as a follow-up to a deferred interaction.
func followup(m discord.MessageUpdate) discord.MessageCreate {
	f := discord.MessageCreate{Flags: discord.MessageFlagEphemeral}
	if m.Content != nil {
		f.Content = *m.Content
	}
	if m.Embeds != nil {
		f.Embeds = *m.Embeds
	}
	return f
}
