package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"
	"github.com/gorilla/websocket"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
)

const (
	botID   snowflake.ID = 1
	guildID snowflake.ID = 10
	chanID  snowflake.ID = 20
)

// fakeDisgoConn implements only the voice.Conn methods the adapter uses; others panic.
type fakeDisgoConn struct {
	voice.Conn
	openErr error
	gw      voice.Gateway

	mu       sync.Mutex
	provider voice.OpusFrameProvider
	opened   snowflake.ID
	deaf     bool
	closes   int
	early    bool // provider was set before Open
}

func (c *fakeDisgoConn) SetOpusFrameProvider(p voice.OpusFrameProvider) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.provider = p
	c.early = c.opened == 0
}

func (c *fakeDisgoConn) Open(_ context.Context, ch snowflake.ID, _ bool, deaf bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opened, c.deaf = ch, deaf
	return c.openErr
}

func (c *fakeDisgoConn) Gateway() voice.Gateway { return c.gw }

func (c *fakeDisgoConn) Close(context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closes++
}

type fakeManager struct {
	voice.Manager
	conn *fakeDisgoConn
}

func (m *fakeManager) CreateConn(snowflake.ID) voice.Conn { return m.conn }

func newVoice(dc *fakeDisgoConn) (*Voice, *clock.Fake) {
	clk := clock.NewFake(time.Unix(0, 0))
	return &Voice{Manager: &fakeManager{conn: dc}, Clock: clk, UserID: botID, Log: slog.New(slog.DiscardHandler)}, clk
}

func newVoiceNoClock(dc *fakeDisgoConn) *Voice {
	v, _ := newVoice(dc)
	return v
}

// stateUpdate sends v a voice state update for user in guildID; channel nil means they left.
func stateUpdate(v *Voice, user snowflake.ID, channel *snowflake.ID) {
	v.OnVoiceStateUpdate(&events.GuildVoiceStateUpdate{GenericGuildVoiceState: &events.GenericGuildVoiceState{
		VoiceState: discord.VoiceState{GuildID: guildID, UserID: user, ChannelID: channel},
	}})
}

func join(t *testing.T, v *Voice) *conn {
	t.Helper()
	vc, err := v.Join(context.Background(), guildID, chanID)
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	c := vc.(*conn)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func TestJoin(t *testing.T) {
	dc := &fakeDisgoConn{}
	v, _ := newVoice(dc)
	join(t, v)
	if dc.opened != chanID || !dc.deaf || dc.provider == nil || dc.early {
		t.Errorf("opened %v deaf %v provider %v early %v; want channel %v, deafened, provider set after Open",
			dc.opened, dc.deaf, dc.provider, dc.early, chanID)
	}
}

func TestJoinFailure(t *testing.T) {
	dc := &fakeDisgoConn{openErr: errors.New("no permission")}
	v, _ := newVoice(dc)
	if _, err := v.Join(context.Background(), guildID, chanID); err == nil || !errors.Is(err, dc.openErr) {
		t.Fatalf("Join err = %v, want wrapped %v", err, dc.openErr)
	}
	if dc.closes != 1 || len(v.conns) != 0 {
		t.Errorf("closes = %d, conns = %d; want the failed connection closed and forgotten", dc.closes, len(v.conns))
	}
}

func TestPacketsInOrder(t *testing.T) {
	dc := &fakeDisgoConn{}
	c := join(t, newVoiceNoClock(dc))
	for i := range packetBuffer {
		if err := c.WriteOpus([]byte{byte(i)}); err != nil {
			t.Fatalf("WriteOpus %d: %v", i, err)
		}
	}
	for i := range packetBuffer {
		got, err := dc.provider.ProvideOpusFrame()
		if err != nil || len(got) != 1 || got[0] != byte(i) {
			t.Fatalf("frame %d = %v, %v", i, got, err)
		}
	}
	if got, err := dc.provider.ProvideOpusFrame(); got != nil || err != nil {
		t.Errorf("empty queue gave %v, %v; want silence (nil, nil)", got, err)
	}
}

func TestWriteBlocksUntilTaken(t *testing.T) {
	dc := &fakeDisgoConn{}
	c := join(t, newVoiceNoClock(dc))
	for range packetBuffer {
		_ = c.WriteOpus([]byte{0})
	}
	done := make(chan error, 1)
	go func() { done <- c.WriteOpus([]byte{9}) }()
	select {
	case err := <-done:
		t.Fatalf("WriteOpus on a full buffer returned %v without waiting", err)
	case <-time.After(20 * time.Millisecond):
	}
	_, _ = dc.provider.ProvideOpusFrame()
	if err := <-done; err != nil {
		t.Fatalf("WriteOpus after a frame was taken: %v", err)
	}
}

func TestWriteStall(t *testing.T) {
	dc := &fakeDisgoConn{}
	v, clk := newVoice(dc)
	c := join(t, v)
	for range packetBuffer {
		_ = c.WriteOpus([]byte{0})
	}
	done := make(chan error, 1)
	go func() { done <- c.WriteOpus([]byte{9}) }()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case err := <-done:
			if !errors.Is(err, errVoiceStalled) {
				t.Fatalf("WriteOpus = %v, want errVoiceStalled", err)
			}
			if err := <-c.Disconnected(); !errors.Is(err, errVoiceStalled) {
				t.Errorf("Disconnected = %v", err)
			}
			if err := c.WriteOpus([]byte{1}); err == nil {
				t.Error("WriteOpus after a stall succeeded")
			}
			return
		case <-time.After(2 * time.Millisecond):
			clk.Advance(writeTimeout)
		case <-deadline:
			t.Fatal("WriteOpus never timed out")
		}
	}
}

func TestVoiceStateUpdate(t *testing.T) {
	ch, other := chanID, snowflake.ID(99)
	tests := []struct {
		name    string
		user    snowflake.ID
		channel *snowflake.ID
		dropped bool
	}{
		{"bot left", botID, nil, true},
		{"bot moved", botID, &other, false},
		{"someone else left", other, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := newVoiceNoClock(&fakeDisgoConn{})
			c := join(t, v)
			stateUpdate(v, botID, &ch)
			stateUpdate(v, tt.user, tt.channel)
			select {
			case err := <-c.Disconnected():
				if !tt.dropped || !errors.Is(err, player.ErrDisconnected) {
					t.Errorf("Disconnected = %v, want dropped=%v", err, tt.dropped)
				}
			default:
				if tt.dropped {
					t.Error("no disconnect reported")
				}
			}
		})
	}
}

// The leave echoing a previous connection's Close can arrive after the rejoin; it must not drop
// the new connection.
func TestStaleLeave(t *testing.T) {
	ch := chanID
	v := newVoiceNoClock(&fakeDisgoConn{})
	old := join(t, v)
	stateUpdate(v, botID, &ch)
	_ = old.Close(context.Background())
	c := join(t, v)
	stateUpdate(v, botID, nil) // late echo of old's Close
	select {
	case err := <-c.Disconnected():
		t.Fatalf("new connection dropped by a stale leave: %v", err)
	default:
	}
	stateUpdate(v, botID, &ch)
	stateUpdate(v, botID, nil)
	if err := <-c.Disconnected(); !errors.Is(err, player.ErrDisconnected) {
		t.Errorf("Disconnected = %v", err)
	}
}

func TestClose(t *testing.T) {
	dc := &fakeDisgoConn{}
	v := newVoiceNoClock(dc)
	c := join(t, v)
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteOpus([]byte{1}); !errors.Is(err, errClosed) {
		t.Errorf("WriteOpus after Close = %v, want errClosed", err)
	}
	if dc.closes != 1 || len(v.conns) != 0 {
		t.Errorf("closes = %d, conns = %d", dc.closes, len(v.conns))
	}
	// disgo's sender only exits on a failed send, so a closed conn must still give it a frame.
	if got, _ := dc.provider.ProvideOpusFrame(); len(got) == 0 {
		t.Error("closed conn gave disgo no frame, so its sender never exits")
	}
	stateUpdate(v, botID, nil)
	select {
	case err := <-c.Disconnected():
		t.Errorf("Disconnected after Close = %v", err)
	default:
	}
}

type fakeGateway struct{ voice.Gateway }

// A voice gateway closing for good is a disconnect only on 4014; other closes are voice failures
// the worker rejoins after, even though disgo's own Close then sends a leave.
func TestGatewayClose(t *testing.T) {
	ch := chanID
	tests := []struct {
		name    string
		err     error
		removed bool
		code    string // in the reported error (a kick reports plain ErrDisconnected)
	}{
		{"kicked", realCloseErr(t, 4014), true, ""},
		{"session invalid", realCloseErr(t, 4006), false, "(code 4006)"},
		{"wrapped session invalid", fmt.Errorf("open: %w", realCloseErr(t, 4006)), false, "(code 4006)"},
		{"reconnect gave up", errors.New("dial tcp: i/o timeout"), false, "(code 0)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := &fakeGateway{}
			dc := &fakeDisgoConn{gw: gw}
			v := newVoiceNoClock(dc)
			c := join(t, v)
			stateUpdate(v, botID, &ch)
			var nextRan bool
			v.onGatewayClose(func(g voice.Gateway, err error) {
				nextRan = g == gw && err == tt.err
				stateUpdate(v, botID, nil) // disgo's Close leaves the channel
			})(gw, tt.err)
			// Only a kick goes to disgo's handler; otherwise its fresh-session reopen would race
			// the worker's rejoin, so the conn is closed directly.
			if nextRan != tt.removed {
				t.Errorf("disgo's close handler ran = %v, want %v", nextRan, tt.removed)
			}
			dc.mu.Lock()
			closes := dc.closes
			dc.mu.Unlock()
			if !tt.removed && closes != 1 {
				t.Errorf("disgo conn closed %d times, want 1", closes)
			}
			err := <-c.Disconnected()
			if got := errors.Is(err, player.ErrDisconnected); got != tt.removed {
				t.Errorf("Disconnected = %v, want ErrDisconnected=%v", err, tt.removed)
			}
			if !strings.Contains(err.Error(), tt.code) {
				t.Errorf("Disconnected = %v, want it to name %s", err, tt.code)
			}
			if !tt.removed && !errors.Is(err, tt.err) {
				t.Errorf("Disconnected = %v, want it to wrap %v", err, tt.err)
			}
		})
	}
}

// realCloseErr returns the error gorilla's NextReader gives when the server closes with code,
// which is what disgo's voice gateway hands its close handler.
func realCloseErr(t *testing.T, code int) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, "bye"))
		_, _, _ = c.NextReader() // wait for the client's close reply
	}))
	defer srv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _, err = c.NextReader()
	return err
}

// A close for a gateway no connection uses still runs disgo's handler.
func TestGatewayCloseUnknown(t *testing.T) {
	v := newVoiceNoClock(&fakeDisgoConn{gw: &fakeGateway{}})
	join(t, v)
	var ran bool
	v.onGatewayClose(func(voice.Gateway, error) { ran = true })(&fakeGateway{}, errors.New("x"))
	if !ran {
		t.Error("next not called")
	}
}
