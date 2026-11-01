// Package player owns per-guild playback: one worker goroutine per guild (SPEC §7.4).
package player

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
)

// QueueEntry is a track in a guild's queue.
type QueueEntry struct {
	Track       search.Track
	RequestedBy snowflake.ID
	AddedAt     time.Time
}

// guildPlayer is one guild's playback state. Unexported because only that
// guild's worker goroutine may read or write it; others send commands.
type guildPlayer struct {
	guildID        snowflake.ID
	voiceChannelID snowflake.ID
	nowPlaying     *QueueEntry
	queue          []QueueEntry
	paused         bool
	aloneTimer     clock.Timer
	idleTimer      clock.Timer
}
