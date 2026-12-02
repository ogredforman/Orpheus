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

// ruleCommand is the command-or-group choice of /settings permissions (ADR 0002).
func ruleCommand() discord.ApplicationCommandOptionString {
	choices := make([]discord.ApplicationCommandOptionChoiceString, len(ruleTargets))
	for i, t := range ruleTargets {
		choices[i] = discord.ApplicationCommandOptionChoiceString{Name: t, Value: t}
	}
	return discord.ApplicationCommandOptionString{Name: "command", Description: "A command, or a group: controls (pause, resume, skip, stop, loop), queue (view and change), all", Required: true, Choices: choices}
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
			discord.ApplicationCommandOptionSubCommand{Name: "clear", Description: "Empty the queue (the current song keeps playing)"},
		},
	},
	discord.SlashCommandCreate{Name: "shuffle", Description: "Shuffle the songs waiting in the queue", Contexts: guildOnly},
	discord.SlashCommandCreate{
		Name: "loop", Description: "Repeat the current song or the whole queue", Contexts: guildOnly,
		Options: []discord.ApplicationCommandOption{discord.ApplicationCommandOptionString{
			Name: "mode", Description: "What to repeat", Required: true,
			Choices: []discord.ApplicationCommandOptionChoiceString{
				{Name: "Off", Value: "off"},
				{Name: "This song", Value: "track"},
				{Name: "The whole queue", Value: "queue"},
			},
		}},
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
			discord.ApplicationCommandOptionSubCommandGroup{
				Name: "permissions", Description: "Choose who can use which commands",
				Options: []discord.ApplicationCommandOptionSubCommand{
					{Name: "allow", Description: "Let only members with this role (or another allowed one) use a command",
						Options: []discord.ApplicationCommandOption{ruleCommand(), discord.ApplicationCommandOptionRole{Name: "role", Description: "The role", Required: true}}},
					{Name: "deny", Description: "Stop a role or a person from using a command",
						Options: []discord.ApplicationCommandOption{ruleCommand(), discord.ApplicationCommandOptionMentionable{Name: "target", Description: "The role or person", Required: true}}},
					{Name: "clear", Description: "Remove a command's rules, or only the ones naming a role or person",
						Options: []discord.ApplicationCommandOption{ruleCommand(), discord.ApplicationCommandOptionMentionable{Name: "target", Description: "Only clear rules naming this role or person"}}},
					{Name: "show", Description: "Show this server's command rules"},
				},
			},
		},
	},
}
