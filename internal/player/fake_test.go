package player

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
)

// fakeStreamer yields packets synthetic Opus packets per track, then io.EOF (SPEC §10.4).
// Configure it before use; Open is then safe for concurrent use, but each source belongs to one goroutine.
type fakeStreamer struct {
	packets   int
	openErr   error // when set, Open fails with it
	failAfter int   // when > 0, NextPacket fails with failErr after this many packets
	failErr   error
	failOpens map[string]int // when set, only the first failOpens[URL] opens of each URL fail
	gate      chan struct{}  // when set, each packet waits for a receive (or close) from it
	panicOpen bool           // when set, Open panics

	mu     sync.Mutex
	opens  int
	closes int      // sources closed
	urls   []string // audio URLs opened, in order
	direct []string // their direct Stream URLs, in order
}

var _ Streamer = (*fakeStreamer)(nil)

func (s *fakeStreamer) Open(ctx context.Context, ref search.AudioRef) (OpusSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opens++
	s.urls = append(s.urls, ref.URL)
	s.direct = append(s.direct, ref.Stream)
	if s.panicOpen {
		panic("fake panic")
	}
	if s.openErr != nil {
		return nil, s.openErr
	}
	fail := s.failAfter > 0 && (s.failOpens == nil || urlCount(s.urls, ref.URL) <= s.failOpens[ref.URL])
	return &fakeSource{s: s, ctx: ctx, fail: fail}, nil
}

func urlCount(urls []string, u string) int {
	n := 0
	for _, x := range urls {
		if x == u {
			n++
		}
	}
	return n
}

func (s *fakeStreamer) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

func (s *fakeStreamer) openCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opens
}

func (s *fakeStreamer) openedURLs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.urls)
}

type fakeSource struct {
	s      *fakeStreamer
	ctx    context.Context
	fail   bool
	sent   int
	closed bool
}

func (src *fakeSource) NextPacket() ([]byte, error) {
	if src.s.gate != nil {
		select {
		case <-src.s.gate:
		case <-src.ctx.Done():
			return nil, src.ctx.Err()
		}
	}
	switch {
	case src.closed:
		return nil, errors.New("fake source closed")
	case src.fail && src.sent >= src.s.failAfter:
		return nil, src.s.failErr
	case src.sent >= src.s.packets:
		return nil, io.EOF
	}
	src.sent++
	return []byte{byte(src.sent)}, nil
}

func (src *fakeSource) Close() error {
	src.s.mu.Lock()
	src.s.closes++
	src.s.mu.Unlock()
	src.closed = true
	return nil
}

// fakeVoice records joins and hands out fakeConns (SPEC §10.4). Safe for concurrent use.
type fakeVoice struct {
	joinErr    error       // when set, Join fails with it
	clock      *clock.Fake // with writeDelay: advanced by writeDelay[n] during write n (1-based) of each conn
	writeDelay map[int]time.Duration

	mu       sync.Mutex
	failNext int            // when > 0, the next failNext joins fail
	tries    int            // Join calls, including failed ones
	joins    []snowflake.ID // channel ids of successful joins, in order
	conns    []*fakeConn
}

var _ Voice = (*fakeVoice)(nil)

func (v *fakeVoice) Join(_ context.Context, _, channelID snowflake.ID) (VoiceConn, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.tries++
	if v.joinErr != nil {
		return nil, v.joinErr
	}
	if v.failNext > 0 {
		v.failNext--
		return nil, errors.New("fake join failed")
	}
	c := &fakeConn{disc: make(chan error, 1), clock: v.clock, delay: v.writeDelay}
	v.joins = append(v.joins, channelID)
	v.conns = append(v.conns, c)
	return c, nil
}

// fakeConn records written packets and Close calls, and can simulate a disconnect.
type fakeConn struct {
	disc  chan error
	clock *clock.Fake
	delay map[int]time.Duration

	mu      sync.Mutex
	packets [][]byte
	closes  int
}

var _ VoiceConn = (*fakeConn)(nil)

func (c *fakeConn) WriteOpus(p []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closes > 0 {
		return errors.New("fake conn closed")
	}
	c.packets = append(c.packets, slices.Clone(p))
	if d := c.delay[len(c.packets)]; d > 0 {
		c.clock.Advance(d)
	}
	return nil
}

func (c *fakeConn) Disconnected() <-chan error { return c.disc }

func (c *fakeConn) Close(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closes++
	return nil
}

// disconnect simulates Discord dropping the connection; only the first call is delivered.
func (c *fakeConn) disconnect(err error) {
	select {
	case c.disc <- err:
	default:
	}
}

func (c *fakeConn) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes
}

func (c *fakeConn) written() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.packets)
}

func drain(t *testing.T, src OpusSource) (n int, err error) {
	t.Helper()
	for {
		if _, err = src.NextPacket(); err != nil {
			return n, err
		}
		n++
	}
}

func TestFakeStreamer(t *testing.T) {
	boom := errors.New("stream died")
	tests := []struct {
		name    string
		s       *fakeStreamer
		wantN   int
		wantErr error
	}{
		{"plays to EOF", &fakeStreamer{packets: 3}, 3, io.EOF},
		{"empty track", &fakeStreamer{}, 0, io.EOF},
		{"fails after K", &fakeStreamer{packets: 5, failAfter: 2, failErr: boom}, 2, boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, err := tt.s.Open(context.Background(), search.AudioRef{})
			if err != nil {
				t.Fatal(err)
			}
			n, err := drain(t, src)
			if n != tt.wantN || err != tt.wantErr {
				t.Errorf("got %d packets, err %v; want %d, %v", n, err, tt.wantN, tt.wantErr)
			}
		})
	}

	if _, err := (&fakeStreamer{openErr: boom}).Open(context.Background(), search.AudioRef{}); err != boom {
		t.Errorf("Open err = %v, want injected", err)
	}
	src, _ := (&fakeStreamer{packets: 3}).Open(context.Background(), search.AudioRef{})
	src.Close()
	if _, err := src.NextPacket(); err == nil || err == io.EOF {
		t.Errorf("NextPacket after Close = %v, want error", err)
	}
}

func TestFakeVoice(t *testing.T) {
	ctx := context.Background()
	v := &fakeVoice{}
	vc, err := v.Join(ctx, 1, 42)
	if err != nil {
		t.Fatal(err)
	}
	conn := vc.(*fakeConn)
	conn.WriteOpus([]byte{1})
	conn.WriteOpus([]byte{2})
	if got := conn.written(); len(got) != 2 || got[1][0] != 2 {
		t.Errorf("written = %v", got)
	}

	conn.disconnect(errors.New("dropped"))
	conn.disconnect(errors.New("ignored"))
	if err := <-conn.Disconnected(); err == nil || err.Error() != "dropped" {
		t.Errorf("Disconnected = %v", err)
	}

	conn.Close(ctx)
	if err := conn.WriteOpus([]byte{3}); err == nil {
		t.Error("WriteOpus after Close succeeded")
	}
	if !slices.Equal(v.joins, []snowflake.ID{42}) || conn.closes != 1 {
		t.Errorf("joins %v, closes %d", v.joins, conn.closes)
	}

	boom := errors.New("no permission")
	if _, err := (&fakeVoice{joinErr: boom}).Join(ctx, 1, 2); err != boom {
		t.Errorf("Join err = %v, want injected", err)
	}
}
