package audio

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// dialer fakes the network: networks in ok connect, the rest fail.
func dialer(ok ...string) func(context.Context, string, string) (net.Conn, error) {
	return func(_ context.Context, network, _ string) (net.Conn, error) {
		if !slices.Contains(ok, network) {
			return nil, errors.New("no route")
		}
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
}

func TestRouteCheck(t *testing.T) {
	tests := []struct {
		name   string
		before bool     // ipv4 forced before the check
		ok     []string // networks that connect
		want   bool
		logs   int
	}{
		{"ipv6 broken", false, []string{"tcp4"}, true, 1},
		{"both work", false, []string{"tcp4", "tcp6"}, false, 0},
		{"ipv6 only", false, []string{"tcp6"}, false, 0},
		{"both fail keeps forced", true, nil, true, 0},
		{"both fail keeps default", false, nil, false, 0},
		{"ipv6 fixed", true, []string{"tcp4", "tcp6"}, false, 1},
		{"still broken logs nothing", true, []string{"tcp4"}, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := &Route{Dial: dialer(tt.ok...), Clock: clock.NewFake(time.Unix(0, 0)), Log: slog.New(slog.NewTextHandler(&buf, nil))}
			r.ipv4.Store(tt.before)
			r.Check(context.Background())
			if got := slices.Contains(r.args(), "--force-ipv4"); got != tt.want {
				t.Errorf("forced = %v, want %v", got, tt.want)
			}
			if n := strings.Count(buf.String(), "\n"); n != tt.logs {
				t.Errorf("logged %d lines, want %d: %s", n, tt.logs, buf.String())
			}
		})
	}
}

func TestRouteCheckTimeout(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	started := make(chan struct{})
	ok := dialer("tcp4")
	r := &Route{Clock: clk, Log: slog.New(slog.DiscardHandler), Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == "tcp6" {
			close(started)
			<-ctx.Done() // a dead route that never answers
			return nil, ctx.Err()
		}
		return ok(ctx, network, addr)
	}}
	done := make(chan struct{})
	go func() { r.Check(context.Background()); close(done) }()
	<-started
	clk.Advance(routeTimeout)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Check did not give up after routeTimeout")
	}
	if !slices.Equal(r.args(), []string{"--force-ipv4"}) {
		t.Errorf("args = %q, want --force-ipv4", r.args())
	}
}

func TestRouteNil(t *testing.T) {
	var r *Route
	if a := r.args(); a != nil {
		t.Errorf("nil Route args = %q, want none", a)
	}
}
