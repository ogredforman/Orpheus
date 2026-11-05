// Package store persists history and per-guild settings in SQLite.
package store

import (
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// HistoryEntry is a completed or skipped play.
type HistoryEntry struct {
	GuildID     snowflake.ID
	Title       string
	Artist      string
	SourceURL   string
	CatalogID   string // empty for direct URLs
	RequestedBy snowflake.ID
	PlayedAt    time.Time
}

// GuildSettings holds per-guild overrides. A zero duration means "use the default".
type GuildSettings struct {
	GuildID      snowflake.ID
	AloneTimeout time.Duration
	IdleTimeout  time.Duration
}

// RuleKind is what a PermissionRule does.
type RuleKind string

const (
	AllowRole RuleKind = "allow_role" // only members with an allowed role may use the command
	DenyRole  RuleKind = "deny_role"  // members with this role may not use it
	DenyUser  RuleKind = "deny_user"  // this user may not use it
)

// PermissionRule limits who may use a command, or a group of commands, in a guild (ADR 0002).
type PermissionRule struct {
	GuildID  snowflake.ID
	Command  string // a command name or a group ("controls", "all")
	Kind     RuleKind
	TargetID snowflake.ID // a role id, or a user id for DenyUser
}
