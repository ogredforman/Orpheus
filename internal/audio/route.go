package audio

import (
	"cmp"
	"context"
	"log/slog"
	"net"
	"sync/atomic"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

const (
	routeHost     = "www.youtube.com:443"
	routeTimeout  = 2 * time.Second  // per check; bounds the startup delay
	routeInterval = 10 * time.Minute // between rechecks in Loop
)

// Route tells yt-dlp to use IPv4 when this machine's IPv6 route to YouTube is broken: a dead
// route makes yt-dlp wait out every connection attempt (minutes per lookup) before it tries
// IPv4. It changes nothing while IPv6 works, or when neither works, so IPv6-only hosts keep
// working (SPEC §9 Resilience). A nil *Route adds no flags. It is safe for concurrent use.
type Route struct {
	Dial  func(ctx context.Context, network, addr string) (net.Conn, error) // nil = net.Dialer
	Clock clock.Clock                                                       // nil = clock.Real()
	Log   *slog.Logger                                                      // nil = slog.Default()

	ipv4 atomic.Bool
}

// Check dials YouTube over tcp6 and tcp4 at once, for at most routeTimeout, and forces IPv4 when
// only tcp4 connects. When both fail (the network is down) the current mode is kept.
func (r *Route) Check(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := r.clock().AfterFunc(routeTimeout, cancel)
	defer t.Stop()

	v6, v4 := make(chan bool, 1), make(chan bool, 1)
	go func() { v6 <- r.reach(ctx, "tcp6") }()
	go func() { v4 <- r.reach(ctx, "tcp4") }()
	ok6, ok4 := <-v6, <-v4
	if !ok6 && !ok4 {
		return
	}
	force := !ok6
	if r.ipv4.Swap(force) == force {
		return
	}
	log := cmp.Or(r.Log, slog.Default())
	if force {
		log.Info("IPv6 can't reach YouTube from this machine (broken or not set up); using IPv4.")
	} else {
		log.Info("IPv6 reaches YouTube again; no longer forcing IPv4.")
	}
}

// Loop rechecks every routeInterval until ctx is done. The caller runs the first Check.
func (r *Route) Loop(ctx context.Context) {
	for sleep(ctx, r.clock(), routeInterval) == nil {
		r.Check(ctx)
	}
}

func (r *Route) clock() clock.Clock {
	if r.Clock == nil {
		return clock.Real()
	}
	return r.Clock
}

func (r *Route) reach(ctx context.Context, network string) bool {
	dial := r.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	c, err := dial(ctx, network, routeHost)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// args are the extra yt-dlp flags for the current route.
func (r *Route) args() []string {
	if r != nil && r.ipv4.Load() {
		return []string{"--force-ipv4"}
	}
	return nil
}
