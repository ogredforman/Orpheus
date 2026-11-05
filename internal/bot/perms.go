package bot

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/ogredforman/Orpheus/internal/store"
)

// RuleStore reads a guild's command permission rules (ADR 0002).
type RuleStore interface {
	Rules(ctx context.Context, guildID snowflake.ID) ([]store.PermissionRule, error)
}

// rulesTimeout bounds the rules lookup so a wedged database can't stall the listener; on timeout
// the command is allowed, like any unreadable rules.
const rulesTimeout = time.Second

// groups maps a command to the group its rules also come from; every command is in "all" too.
var groups = map[string]string{"pause": "controls", "resume": "controls", "skip": "controls", "stop": "controls"}

// scopes lists where a command's rules come from, most specific first.
func scopes(command string) []string {
	if g, ok := groups[command]; ok {
		return []string{command, g, "all"}
	}
	return []string{command, "all"}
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

// gate reports whether the member may use command in guild, answering them privately when not.
// /settings needs an admin; other commands follow the guild's rules, which never bind admins.
// If the rules can't be read the command is allowed, so a database error locks nobody out.
func (p *plays) gate(ctx context.Context, guild *snowflake.ID, m *discord.ResolvedMember, command string, answer func(discord.MessageCreate) error) bool {
	if command == "" || guild == nil || m == nil || isAdmin(m) {
		return true
	}
	msg := "You can't use /" + command + " in this server. A server admin can change that with /settings permissions."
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
		if permits(rules, command, m.User.ID, append(slices.Clone(m.RoleIDs), *guild)) {
			return true
		}
	}
	p.respond(answer(ephemeral(colorError, msg)))
	return false
}
