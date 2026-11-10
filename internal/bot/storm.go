package bot

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// Reconnect-storm guard (PLAN 3.20). Discord resets a bot's token after about 1,000 identifies
// in a short time, and a library bug can make disgo reconnect forever (PLAN 3.19). Every identify
// disgo sends first waits on its IdentifyRateLimiter, so Orpheus plugs stormGuard in there.
// Resumes don't pass through it; Discord doesn't count them toward the reset.
const (
	stormBudget = 5 // identifies allowed at once within stormWindow
	stormWindow = 10 * time.Minute
	stableAfter = 10 * time.Minute // a session up this long ends the hold-back
)

// stormSteps are the waits once the budget is spent, the last one repeating.
var stormSteps = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

// budget decides how long each identify waits. Once it has held one back, every later identify
// waits too until a session stays up stableAfter, so a storm can't burst again after a hold.
type budget struct {
	recent []time.Time // release times of identifies within stormWindow
	last   time.Time   // release time of the latest identify
	level  int         // index into stormSteps; 0 = not holding back
}

// hold returns how long an identify asked for at now must wait, and records it.
func (b *budget) hold(now time.Time) time.Duration {
	if !b.last.IsZero() && now.Sub(b.last) >= stableAfter {
		b.recent, b.level = nil, 0
	}
	kept := b.recent[:0]
	for _, t := range b.recent {
		if now.Sub(t) < stormWindow {
			kept = append(kept, t)
		}
	}
	b.recent = kept
	var wait time.Duration
	if b.level > 0 || len(b.recent) >= stormBudget {
		wait = stormSteps[min(b.level, len(stormSteps)-1)]
		b.level++
	}
	b.last = now.Add(wait)
	b.recent = append(b.recent, b.last)
	return wait
}

// stormGuard is disgo's gateway.IdentifyRateLimiter.
type stormGuard struct {
	clock clock.Clock
	log   *slog.Logger
	done  <-chan struct{} // Run's ctx: stop waiting at shutdown (disgo's reconnects pass Background)
	errs  *lastErr

	mu sync.Mutex
	b  budget
}

func (g *stormGuard) Wait(ctx context.Context, _ int) error {
	now := g.clock.Now()
	g.mu.Lock()
	wait := g.b.hold(now)
	g.mu.Unlock()
	if wait == 0 {
		return nil
	}
	g.log.Error("Orpheus keeps failing to stay connected to Discord, so it is waiting before it tries again.",
		"retry_in", wait, "retry_at", now.Add(wait).Format(time.RFC3339), "last_error", g.errs.get())
	fired := make(chan struct{})
	t := g.clock.AfterFunc(wait, func() { close(fired) })
	defer t.Stop()
	select {
	case <-fired:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-g.done:
		return context.Canceled
	}
}

func (g *stormGuard) Unlock(int)            {}
func (g *stormGuard) Close(context.Context) {}

// lastErr wraps the gateway's log handler and remembers its latest warning or error, so the
// hold-back line can say what keeps failing.
type lastErr struct {
	slog.Handler
	last *lastErrState
}

type lastErrState struct {
	mu  sync.Mutex
	msg string
}

func newLastErr(h slog.Handler) *lastErr { return &lastErr{h, &lastErrState{}} }

func (h *lastErr) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		msg := r.Message
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "err" || a.Key == "error" {
				msg += ": " + a.Value.String()
				return false
			}
			return true
		})
		h.last.mu.Lock()
		h.last.msg = msg
		h.last.mu.Unlock()
	}
	return h.Handler.Handle(ctx, r)
}

func (h *lastErr) WithAttrs(as []slog.Attr) slog.Handler {
	return &lastErr{h.Handler.WithAttrs(as), h.last}
}
func (h *lastErr) WithGroup(name string) slog.Handler {
	return &lastErr{h.Handler.WithGroup(name), h.last}
}

func (h *lastErr) get() string {
	h.last.mu.Lock()
	defer h.last.mu.Unlock()
	return h.last.msg
}
