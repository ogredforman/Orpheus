package bot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/ogredforman/Orpheus/internal/store"
)

// RuleStore reads and edits a guild's command permission rules (ADR 0002).
type RuleStore interface {
	Rules(ctx context.Context, guildID snowflake.ID) ([]store.PermissionRule, error)
	AddRule(ctx context.Context, r store.PermissionRule) error
	RemoveRules(ctx context.Context, guildID snowflake.ID, command string, target snowflake.ID) (int, error)
}

// ruleTargets are the commands and groups a rule can name (ADR 0002), in the order /settings
// permissions offers them.
var ruleTargets = []string{"play", "pause", "resume", "skip", "stop", "queue view", "queue change", "shuffle", "loop", "history", "controls", "queue", "all"}

// rulesTimeout bounds the rules lookup so a wedged database can't stall the listener; on timeout
// the command is allowed, like any unreadable rules.
const rulesTimeout = time.Second

// groups maps a rule target to the group its rules also come from, followed up the chain; every
// command is in "all" too. "queue" covers both queue targets, so rules saved before the split keep
// their meaning; /shuffle changes the queue and /loop is a playback control (ADR 0002).
var groups = map[string]string{
	"pause": "controls", "resume": "controls", "skip": "controls", "stop": "controls", "loop": "controls",
	"shuffle": "queue change", "queue change": "queue", "queue view": "queue",
}

// scopes lists where a command's rules come from, most specific first.
func scopes(command string) []string {
	sc := []string{command}
	for g, ok := groups[command]; ok; g, ok = groups[g] {
		sc = append(sc, g)
	}
	return append(sc, "all")
}

// ruleName is the rule target a slash command and its subcommand are checked against: /queue show
// is "queue view", the rest of /queue is "queue change", and any other command is its own name.
func ruleName(name, sub string) string {
	switch {
	case name != "queue":
		return name
	case sub == "show":
		return "queue view"
	}
	return "queue change"
}

// permits applies the guild's rules to a non-admin member (ADR 0002): a user deny or role deny in
// any scope refuses; otherwise the most specific scope with an allow-list decides; with none, allowed.
// roles must include the guild id, which is the @everyone role.
func permits(rules []store.PermissionRule, command string, user snowflake.ID, roles []snowflake.ID) bool {
	sc := scopes(command)
	allow := map[string][]snowflake.ID{}
	for _, r := range rules {
		if !slices.Contains(sc, r.Command) {
			continue
		}
		switch r.Kind {
		case store.DenyUser:
			if r.TargetID == user {
				return false
			}
		case store.DenyRole:
			if slices.Contains(roles, r.TargetID) {
				return false
			}
		case store.AllowRole:
			allow[r.Command] = append(allow[r.Command], r.TargetID)
		}
	}
	for _, s := range sc {
		if list, ok := allow[s]; ok {
			return slices.ContainsFunc(list, func(id snowflake.ID) bool { return slices.Contains(roles, id) })
		}
	}
	return true
}

// isAdmin reports whether a member may manage Orpheus: Administrator or Manage Server.
func isAdmin(m *discord.ResolvedMember) bool {
	return m.Permissions.Has(discord.PermissionAdministrator) || m.Permissions.Has(discord.PermissionManageGuild)
}

// componentCommand is the command a button or menu counts as for permissions, or "" for ones that
// only page through a message (anyone who sees it may page).
func componentCommand(id string) string {
	switch {
	case strings.HasPrefix(id, npPrefix):
		return strings.TrimPrefix(id, npPrefix)
	case strings.HasPrefix(id, pickPrefix), strings.HasPrefix(id, altPrefix), strings.HasPrefix(id, altPickPrefix), id == historyPickID:
		return "play"
	}
	return ""
}

// gate reports whether the member may use command (with subcommand sub, if any) in guild,
// answering them privately when not. /settings needs an admin; other commands follow the guild's
// rules for ruleName, which never bind admins. If the rules can't be read the command is allowed,
// so a database error locks nobody out.
func (p *plays) gate(ctx context.Context, guild *snowflake.ID, m *discord.ResolvedMember, command, sub string, answer func(discord.MessageCreate) error) bool {
	if command == "" || guild == nil || m == nil || isAdmin(m) {
		return true
	}
	var msg string
	if command == "settings" {
		msg = "Only server admins (Administrator or Manage Server) can change Orpheus's settings."
	} else {
		if p.rules == nil {
			return true
		}
		rctx, cancel := deadline(ctx, p.clock, rulesTimeout)
		rules, err := p.rules.Rules(rctx, *guild)
		cancel()
		if err != nil {
			p.log.Warn("Could not read command permissions; allowing the command.", "guild", *guild, "error", err)
			return true
		}
		if permits(rules, ruleName(command, sub), m.User.ID, append(slices.Clone(m.RoleIDs), *guild)) {
			return true
		}
		typed := strings.TrimSpace(command + " " + sub)
		msg = "You can't use /" + typed + " in this server. A server admin can change that with /settings permissions."
	}
	p.respond(answer(ephemeral(colorError, msg)))
	return false
}

// mention renders a rule's target as a Discord mention; inside an embed it pings nobody.
func mention(r store.PermissionRule) string {
	if r.Kind == store.DenyUser {
		return fmt.Sprintf("<@%d>", r.TargetID)
	}
	return fmt.Sprintf("<@&%d>", r.TargetID)
}

// editRules runs /settings permissions allow, deny, or clear for guild. target is a role id, or a
// user id when isUser; 0 with clear removes all of command's rules.
func (p *plays) editRules(ctx context.Context, guild snowflake.ID, sub, command string, target snowflake.ID, isUser bool) reply {
	if p.rules == nil {
		return noRules()
	}
	if !slices.Contains(ruleTargets, command) {
		return note("Pick a command from the list.")
	}
	r := store.PermissionRule{GuildID: guild, Command: command, Kind: store.AllowRole, TargetID: target}
	if isUser {
		r.Kind = store.DenyUser
	}
	var text string
	var err error
	switch sub {
	case "allow": // Discord's Role option only ever sends a role
		r.Kind = store.AllowRole
		err = p.rules.AddRule(ctx, r)
		text = fmt.Sprintf("Saved. Only members with %s (or another allowed role) can use %s now. Admins always can.", mention(r), command)
	case "deny":
		if !isUser {
			r.Kind = store.DenyRole
		}
		err = p.rules.AddRule(ctx, r)
		text = fmt.Sprintf("Saved. %s can't use %s now. Admins always can.", mention(r), command)
	case "clear":
		var n int
		n, err = p.rules.RemoveRules(ctx, guild, command, target)
		switch {
		case err != nil:
		case n == 0:
			return note("There was nothing to clear for " + command + ".")
		case target == 0:
			text = fmt.Sprintf("Cleared every rule for %s.", command)
		default:
			text = fmt.Sprintf("Cleared the rules for %s that named %s.", command, mention(r))
		}
	default:
		return note("Unknown permissions command.")
	}
	if err != nil {
		p.log.Warn("Saving the permission rules failed.", "guild", guild, "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	return reply{msg: textMsg(colorSuccess, text)}
}

// noRules answers a permissions command when no RuleStore is wired (tests, or a bot without a database).
func noRules() reply { return note("Command permissions aren't available right now.") }

// showRules lists guild's rules, one line per command or group that has any.
func (p *plays) showRules(ctx context.Context, guild snowflake.ID) reply {
	if p.rules == nil {
		return noRules()
	}
	rules, err := p.rules.Rules(ctx, guild)
	if err != nil {
		p.log.Warn("Reading the permission rules failed.", "guild", guild, "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	if len(rules) == 0 {
		return reply{msg: textMsg(colorDefault, "No rules: everyone can use every command.")}
	}
	const footer = "\nAdmins (Administrator or Manage Server) can always use every command."
	// Discord rejects an embed description over 4096 characters; bytes overcount, so this is safe.
	budget := 4096 - len(footer) - len("…and 9999 more rules.\n")
	var b strings.Builder
	hidden := 0
	for _, c := range ruleTargets {
		var allow, deny []string
		for _, r := range rules {
			if r.Command != c {
				continue
			}
			if r.Kind == store.AllowRole {
				allow = append(allow, mention(r))
			} else {
				deny = append(deny, mention(r))
			}
		}
		if allow == nil && deny == nil {
			continue
		}
		line := "**" + c + "**"
		if allow != nil {
			line += " · only: " + strings.Join(allow, ", ")
		}
		if deny != nil {
			line += " · not: " + strings.Join(deny, ", ")
		}
		if hidden > 0 || b.Len()+len(line)+1 > budget {
			hidden += len(allow) + len(deny)
			continue
		}
		b.WriteString(line + "\n")
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "…and %d more rules.\n", hidden)
	}
	b.WriteString(footer)
	m := textMsg(colorDefault, b.String())
	(*m.Embeds)[0].Title = "Command permissions"
	return reply{msg: m}
}
