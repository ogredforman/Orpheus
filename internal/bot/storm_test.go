package bot

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

func TestBudget(t *testing.T) {
	m := time.Minute
	tests := []struct {
		name string
		gaps []time.Duration // time since the previous identify was released
		want []time.Duration
	}{
		{"storm ramps then caps", []time.Duration{0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
			[]time.Duration{0, 0, 0, 0, 0, m, 5 * m, 15 * m, time.Hour, time.Hour}},
		{"slow reconnects never held", []time.Duration{0, 3 * m, 3 * m, 3 * m, 3 * m, 3 * m, 3 * m, 3 * m},
			[]time.Duration{0, 0, 0, 0, 0, 0, 0, 0}},
		{"no burst after a hold", []time.Duration{0, 0, 0, 0, 0, 0, 2 * m},
			[]time.Duration{0, 0, 0, 0, 0, m, 5 * m}},
		{"stable session resets", []time.Duration{0, 0, 0, 0, 0, 0, 0, stableAfter, 0},
			[]time.Duration{0, 0, 0, 0, 0, m, 5 * m, 0, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b budget
			now := time.Unix(0, 0)
			var prev time.Duration
			for i, gap := range tt.gaps {
				now = now.Add(prev + gap) // the next request comes gap after the last release
				prev = b.hold(now)
				if prev != tt.want[i] {
					t.Fatalf("identify %d: wait %v, want %v", i, prev, tt.want[i])
				}
			}
		})
	}
}

func newGuard(clk clock.Clock, done <-chan struct{}) (*stormGuard, *bytes.Buffer) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	errs := newLastErr(slog.NewTextHandler(&bytes.Buffer{}, nil))
	slog.New(errs).Warn("gateway close received", "error", "unknown channel with type 20")
	g := &stormGuard{clock: clk, log: log, done: done, errs: errs}
	for range stormBudget {
		if err := g.Wait(context.Background(), 0); err != nil {
			panic(err)
		}
	}
	return g, &buf
}

func TestStormGuardWaitsAndLogs(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	g, buf := newGuard(clk, nil)
	if buf.Len() != 0 {
		t.Fatalf("logged within budget: %s", buf)
	}
	got := make(chan error)
	go func() { got <- g.Wait(context.Background(), 0) }()
	for i := 0; ; i++ {
		select {
		case err := <-got:
			if err != nil {
				t.Fatal(err)
			}
			line := buf.String()
			for _, want := range []string{"level=ERROR", "retry_in=1m0s", "unknown channel with type 20"} {
				if !strings.Contains(line, want) {
					t.Errorf("log %q lacks %q", line, want)
				}
			}
			return
		default:
		}
		if i > 1000 {
			t.Fatal("Wait never returned")
		}
		clk.Advance(time.Second)
		time.Sleep(time.Millisecond)
	}
}

func TestStormGuardStops(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g, _ := newGuard(clk, nil)
	if err := g.Wait(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ctx: got %v", err)
	}
	done := make(chan struct{})
	close(done)
	g, _ = newGuard(clk, done)
	if err := g.Wait(context.Background(), 0); err == nil {
		t.Error("shutdown: Wait returned nil while held")
	}
}
