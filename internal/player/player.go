package player

import (
	"context"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/store"
)

// Streamer turns an AudioRef into Opus packets (yt-dlp + ffmpeg).
type Streamer interface {
	// Open starts extraction + transcoding and yields 20 ms Opus packets.
	Open(ctx context.Context, ref search.AudioRef) (OpusSource, error)
}

// OpusSource yields one track's Opus packets.
type OpusSource interface {
	NextPacket() ([]byte, error) // io.EOF at end of track
	Close() error
}

// Voice joins Discord voice channels.
type Voice interface {
	Join(ctx context.Context, guildID, channelID snowflake.ID) (VoiceConn, error)
}

// VoiceConn is a live voice connection.
type VoiceConn interface {
	WriteOpus(packet []byte) error
	Disconnected() <-chan error // ErrDisconnected when someone removed the bot from the channel
	Close(ctx context.Context) error
}

// Store persists history and guild settings.
type Store interface {
	AddHistory(ctx context.Context, e store.HistoryEntry) error
	History(ctx context.Context, guildID snowflake.ID, offset, limit int) ([]store.HistoryEntry, error)
	GuildSettings(ctx context.Context, guildID snowflake.ID) (store.GuildSettings, error)
	SetGuildSettings(ctx context.Context, s store.GuildSettings) error
}
