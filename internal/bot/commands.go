package bot

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/omit"
)

// guildOnly limits a command to servers; Orpheus has nothing to do in DMs.
var guildOnly = []discord.InteractionContextType{discord.InteractionContextTypeGuild}

func position(name, desc string) discord.ApplicationCommandOptionInt {
	one := 1
	return discord.ApplicationCommandOptionInt{Name: name, Description: desc, Required: true, MinValue: &one}
}

func minutesOption(name, desc string) discord.ApplicationCommandOptionInt {
	o := position(name, desc)
	o.MaxValue = omit.Ptr(maxTimeout)
	return o
}

// commands is the full MVP command set (SPEC §8 Commands [M]), registered globally at startup.
// /queue has no bare form because Discord doesn't allow one next to subcommands.
var commands = []discord.ApplicationCommandCreate{
	discord.SlashCommandCreate{
		Name: "play", Description: "Play a song, or add it to the queue", Contexts: guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionString{Name: "query", Description: "Song name, artist, or a link", Required: true, Autocomplete: true},
		},
	},
	discord.SlashCommandCreate{Name: "pause", Description: "Pause the music", Contexts: guildOnly},
	discord.SlashCommandCreate{Name: "resume", Description: "Resume the music", Contexts: guildOnly},
	discord.SlashCommandCreate{Name: "skip", Description: "Skip to the next song", Contexts: guildOnly},
	discord.SlashCommandCreate{Name: "stop", Description: "Stop the music, clear the queue, and leave", Contexts: guildOnly},
	discord.SlashCommandCreate{
		Name: "queue", Description: "See or change the queue", Contexts: guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{Name: "show", Description: "Show what's playing and what's next"},
			discord.ApplicationCommandOptionSubCommand{
				Name: "move", Description: "Move a song to another spot in the queue",
				Options: []discord.ApplicationCommandOption{
					position("from", "Where the song is now"),
					position("to", "Where it should go"),
				},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: "swap", Description: "Swap two songs in the queue",
				Options: []discord.ApplicationCommandOption{
					position("a", "First song's spot"),
					position("b", "Second song's spot"),
				},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: "remove", Description: "Take a song out of the queue",
				Options: []discord.ApplicationCommandOption{position("position", "The song's spot in the queue")},
			},
		},
	},
	discord.SlashCommandCreate{Name: "history", Description: "Show recently played songs", Contexts: guildOnly},
	discord.SlashCommandCreate{
		Name: "settings", Description: "Change how Orpheus behaves in this server", Contexts: guildOnly,
		DefaultMemberPermissions: omit.NewPtr(discord.PermissionManageGuild),
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{
				Name: "timeouts", Description: "Set how long I wait before leaving the voice channel",
				Options: []discord.ApplicationCommandOption{
					minutesOption("alone", "Minutes to wait when nobody else is in the voice channel"),
					minutesOption("idle", "Minutes to wait when nothing is playing"),
				},
			},
		},
	},
}
