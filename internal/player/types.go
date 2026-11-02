// Package player owns per-guild playback: one worker goroutine per guild (SPEC §7.4).
package player

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
)

// QueueEntry is a track in a guild's queue.
type QueueEntry struct {
	ID          uint64 // assigned by the worker on enqueue; stable while the entry is queued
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

	d         Deps
	conn      VoiceConn
	nextID    uint64
	play      *playback // nowPlaying's open stream; nil when none
	startedAt time.Time // when nowPlaying started, for history
	retried   bool      // nowPlaying has used its one retry
}

// Deps are a worker's dependencies.
type Deps struct {
	Streamer Streamer
	Voice    Voice
	Store    Store
	Clock    clock.Clock  // clock.Real() when nil
	Log      *slog.Logger // slog.Default() when nil
	// OnEvent is called on the worker goroutine for each Event; it must not block.
	OnEvent func(Event)
}

// EventKind says what happened in an Event.
type EventKind int

const (
	EventStarted EventKind = iota + 1 // Entry started playing
	EventSkipped                      // Entry failed twice and was skipped; Err is the reason
)

// Event reports a playback change for the bot to show (now-playing message, "Skipped" notice).
type Event struct {
	GuildID snowflake.ID
	Kind    EventKind
	Entry   QueueEntry
	Err     error
}

var (
	// ErrPosition means a 1-based queue position is out of range.
	ErrPosition = errors.New("no such queue position")
	// ErrStale means a queue entry id is no longer queued.
	ErrStale = errors.New("that track is no longer in the queue")
	// ErrStopped means the guild worker has exited.
	ErrStopped = errors.New("player stopped")
)

// command runs on the worker goroutine with the worker's context and state.
type command func(context.Context, *guildPlayer)
