// Package bot is the Discord adapter: everything that imports disgo lives here (SPEC §4, §10.2).
package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/godave"
	"github.com/disgoorg/snowflake/v2"
	"github.com/gorilla/websocket"
	"github.com/thomas-vilte/dave-go/session"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
)

const (
	// packetBuffer is how many 20 ms packets may wait for disgo's sender: enough to absorb
	// worker scheduling jitter, small enough that a skip plays at most 60 ms of the old track.
	packetBuffer = 3
	// writeTimeout is how long WriteOpus waits for disgo to take a packet before treating the
	// connection as dead, so a silent voice failure can't hang the guild worker.
	writeTimeout = 2 * time.Second
)

var (
	errClosed       = errors.New("voice connection closed")
	errVoiceStalled = errors.New("discord stopped taking audio")
)

// DaveOption enables DAVE end-to-end voice encryption with pure-Go dave-go; pass it to disgo.New.
func DaveOption() bot.ConfigOpt {
	return bot.WithVoiceManagerConfigOpts(voice.WithDaveSessionCreateFunc(session.CreateFunc()))
}

// Voice is the real player.Voice on disgo's voice manager. Register OnVoiceStateUpdate as an
// event listener so dropped connections are reported.
type Voice struct {
	Manager voice.Manager
	Clock   clock.Clock
	UserID  snowflake.ID // the bot's own user ID
	Log     *slog.Logger

	mu    sync.Mutex
	conns map[snowflake.ID]*conn
}

var _ player.Voice = (*Voice)(nil)

// Join connects to channelID in guildID, deafened, and returns once audio can be sent.
func (v *Voice) Join(ctx context.Context, guildID, channelID snowflake.ID) (player.VoiceConn, error) {
	c := &conn{
		v:     v,
		guild: guildID,
		dc:    v.Manager.CreateConn(guildID),
		pkts:  make(chan []byte, packetBuffer),
		done:  make(chan struct{}),
		disc:  make(chan error, 1),
	}
	v.mu.Lock()
	if v.conns == nil {
		v.conns = map[snowflake.ID]*conn{}
	}
	v.conns[guildID] = c
	v.mu.Unlock()
	if err := c.dc.Open(ctx, channelID, false, true); err != nil {
		_ = c.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("join voice channel: %w", err)
	}
	// Only after Open: the provider starts disgo's sender, which can't write before the
	// connection is set up.
	c.dc.SetOpusFrameProvider(provider{c})
	v.Log.Debug("Joined voice.", "guild", guildID, "channel", channelID)
	return c, nil
}

// OnVoiceStateUpdate reports a dropped connection when Discord takes the bot out of a voice
// channel (kicked or channel deleted).
func (v *Voice) OnVoiceStateUpdate(e *events.GuildVoiceStateUpdate) {
	s := e.VoiceState
	if s.UserID != v.UserID {
		return
	}
	v.mu.Lock()
	c := v.conns[s.GuildID]
	v.mu.Unlock()
	switch {
	case c == nil:
	case s.ChannelID != nil:
		c.joined.Store(true)
	case c.joined.Load() && !c.failed.Load():
		// Gateway events arrive in order, so a leave seen before this conn's own join is the
		// late echo of the previous connection's Close, not this one dropping. A leave after a
		// voice-server failure is disgo's own Close; onGatewayClose reports that one.
		c.drop(player.ErrDisconnected)
	}
}

// codeDisconnected is the voice gateway close code for being kicked or the channel being deleted.
const codeDisconnected = 4014

// closeTimeout bounds closing a disgo voice conn whose gateway failed.
const closeTimeout = 5 * time.Second

// GatewayOption hooks v into disgo's voice gateway closes; pass it to disgo.New.
func (v *Voice) GatewayOption() bot.ConfigOpt {
	create := func(s godave.Session, h voice.EventHandlerFunc, closed voice.CloseHandlerFunc, opts ...voice.GatewayConfigOpt) voice.Gateway {
		return voice.NewGateway(s, h, v.onGatewayClose(closed), opts...)
	}
	return bot.WithVoiceManagerConfigOpts(voice.WithConnConfigOpts(voice.WithConnGatewayCreateFunc(create)))
}

// onGatewayClose wraps disgo's handler for a voice gateway that closed for good (a fatal close
// code, or reconnect tries ran out). Only 4014 means someone removed the bot; anything else is
// reported as a voice failure so the worker rejoins. For those, disgo's handler (since v0.20.0)
// would reopen a fresh session itself, blocking up to 30 s and racing the worker's rejoin, so
// the conn is just closed instead, as disgo did before: the worker owns rejoining.
func (v *Voice) onGatewayClose(next voice.CloseHandlerFunc) voice.CloseHandlerFunc {
	return func(g voice.Gateway, err error) {
		code := 0
		var ce *websocket.CloseError
		if errors.As(err, &ce) {
			code = ce.Code
		}
		c := v.connFor(g)
		kicked := code == codeDisconnected
		if c != nil {
			v.Log.Warn("Voice gateway closed.", "guild", c.guild, "code", code, "err", err, "rejoin", !kicked)
			if !kicked {
				c.failed.Store(true) // before next: its Close sends the leave OnVoiceStateUpdate would see
			}
		}
		if c == nil || kicked {
			next(g, err)
		} else {
			ctx, cancel := deadline(context.Background(), v.Clock, closeTimeout)
			c.dc.Close(ctx)
			cancel()
		}
		if c == nil {
			return
		}
		if kicked {
			c.drop(player.ErrDisconnected) // OnVoiceStateUpdate usually got there first; the Warn above has the code
		} else { // the code goes into the error so the worker's "Voice dropped." line carries it
			c.drop(fmt.Errorf("voice gateway closed (code %d): %w", code, err))
		}
	}
}

// connFor finds the connection using gateway g, or nil.
func (v *Voice) connFor(g voice.Gateway) *conn {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range v.conns {
		if c.dc.Gateway() == g {
			return c
		}
	}
	return nil
}

// conn is a player.VoiceConn; disgo pulls its packets through provider every 20 ms.
type conn struct {
	v     *Voice
	guild snowflake.ID
	dc    voice.Conn
	pkts  chan []byte
	done  chan struct{} // closed by drop or Close; unblocks WriteOpus
	disc  chan error

	once   sync.Once
	joined atomic.Bool // Discord has reported the bot in a channel on this connection
	failed atomic.Bool // the voice gateway closed with a non-4014 code
}

var _ player.VoiceConn = (*conn)(nil)

// WriteOpus queues one packet, waiting for room while disgo paces the sends.
func (c *conn) WriteOpus(p []byte) error {
	select {
	case <-c.done:
		return errClosed
	default:
	}
	select {
	case c.pkts <- p:
		return nil
	default:
	}
	stalled := make(chan struct{})
	t := c.v.Clock.AfterFunc(writeTimeout, func() { close(stalled) })
	defer t.Stop()
	select {
	case c.pkts <- p:
		return nil
	case <-c.done:
		return errClosed
	case <-stalled:
		c.drop(errVoiceStalled)
		return errVoiceStalled
	}
}

func (c *conn) Disconnected() <-chan error { return c.disc }

// Close leaves the voice channel. Safe to call more than once.
func (c *conn) Close(ctx context.Context) error {
	c.stop()
	c.v.mu.Lock()
	if c.v.conns[c.guild] == c {
		delete(c.v.conns, c.guild)
	}
	c.v.mu.Unlock()
	c.dc.Close(ctx)
	return nil
}

// provider is the voice.OpusFrameProvider disgo's sender pulls from.
type provider struct{ c *conn }

// ProvideOpusFrame hands disgo the next packet, or nothing (silence) if none is waiting.
// Once the connection is closed it returns a frame anyway: disgo's sender only exits when a
// send fails on the closed socket, and an idle sender never sends.
func (p provider) ProvideOpusFrame() ([]byte, error) {
	select {
	case b := <-p.c.pkts:
		return b, nil
	case <-p.c.done:
		return voice.SilenceAudioFrame, nil
	default:
		return nil, nil
	}
}

// Close is a no-op: the connection's lifetime is owned by conn.Close.
func (provider) Close() {}

// drop reports a lost connection once; later drops and drops after Close are ignored.
func (c *conn) drop(err error) {
	c.once.Do(func() {
		c.disc <- err
		close(c.done)
	})
}

func (c *conn) stop() { c.once.Do(func() { close(c.done) }) }
