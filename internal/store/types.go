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
