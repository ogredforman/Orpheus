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
	paused         bool      // nowPlaying is paused: run stops reading its packets
	loop           LoopMode  // what plays again when a song ends; reset on leave
	alone          bool      // no non-bot users in the voice channel (SetAlone)
	aloneAt        time.Time // when the alone-timeout ends; zero when not alone
	idleAt         time.Time // when the idle-timeout ends; zero when not idle

	d         Deps
	conn      VoiceConn
	nextID    uint64
	play      *playback     // nowPlaying's open stream; nil when none
	pre       *prepared     // queue[0]'s stream, opened early while nowPlaying plays; nil when none
	startedAt time.Time     // when nowPlaying started, for history
	retried   bool          // nowPlaying has used its one retry
	timing    *timing       // the /play that started nowPlaying, logged on its first packet
	wake      chan struct{} // a timeout timer fired; buffered 1
	rejoin    *rejoin       // a voice reconnect in progress; nil when none
	resume    int           // packets of nowPlaying already sent when voice dropped
	joinedAt  time.Time     // when voice was last joined or rejoined, for the drop log
	sentAt    time.Time     // when the last packet was written to voice, for the drop log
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
	EventStarted  EventKind = iota + 1 // Entry started playing
	EventSkipped                       // Entry failed twice and was skipped; Err is the reason
	EventLeft                          // The worker left voice and cleared the queue; Err is the reason, Entry what was playing (if anything)
	EventPaused                        // Entry was paused at Position
	EventResumed                       // Entry was resumed
	EventFinished                      // The queue ran out; nothing is playing (Entry is empty)
	EventLoop                          // The loop mode changed to Loop while Entry plays
)

// LoopMode is what plays again when a song ends (/loop). It lasts until the worker leaves voice.
type LoopMode int

const (
	LoopOff   LoopMode = iota // play the queue once
	LoopTrack                 // repeat the playing song; /skip moves on and repeats the next one
	LoopQueue                 // put each song at the back of the queue when it ends or is skipped
)

// Event reports a playback change for the bot to show (now-playing message, "Skipped" notice).
type Event struct {
	GuildID snowflake.ID
	Kind    EventKind
	Entry   QueueEntry
	Err     error
	// Position is how far into Entry playback has got (whole 20 ms frames sent).
	Position time.Duration
	Paused   bool     // Entry is paused
	Loop     LoopMode // the loop mode when the event happened
}

var (
	// ErrPosition means a 1-based queue position is out of range.
	ErrPosition = errors.New("no such queue position")
	// ErrStale means a queue entry id is no longer queued.
	ErrStale = errors.New("that track is no longer in the queue")
	// ErrStopped means the guild worker has exited.
	ErrStopped = errors.New("player stopped")
	// ErrNotPlaying means there's nothing to pause, resume, skip, or stop.
	ErrNotPlaying = errors.New("nothing is playing")

	// Reasons in an EventLeft. ErrCrashed is also returned to the caller whose command panicked.
	ErrIdle         = errors.New("left the voice channel because nothing was playing")
	ErrAlone        = errors.New("left the voice channel because everyone else left")
	ErrDisconnected = errors.New("left the voice channel because someone disconnected me")
	ErrVoiceLost    = errors.New("lost the voice connection and couldn't reconnect, so the queue was cleared")
	ErrCrashed      = errors.New("something went wrong, so playback stopped and the queue was cleared")
	ErrUserStopped  = errors.New("stopped playback and cleared the queue")
)

// command runs on the worker goroutine with the worker's context and state.
type command func(context.Context, *guildPlayer)
