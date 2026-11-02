package player

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/store"
)

const (
	joinTimeout  = 15 * time.Second // joining a voice channel
	openTimeout  = 30 * time.Second // Streamer.Open: yt-dlp extraction until the first audio
	stallTimeout = 15 * time.Second // one NextPacket; longer means the download stalled
)

// errStalled is the skip reason shown when a stream stops responding.
var errStalled = errors.New("the audio source stopped responding")

// Worker is a handle to one guild's worker goroutine (SPEC §7.4). Its methods are safe for
// concurrent use; each sends a command and waits for the worker to run it.
type Worker struct {
	cmds chan command
	done chan struct{}
}

// Start launches the worker for guildID. It runs until ctx is cancelled, then stops playback and leaves voice.
func Start(ctx context.Context, guildID snowflake.ID, d Deps) *Worker {
	d.Clock = cmp.Or(d.Clock, clock.Real())
	d.Log = cmp.Or(d.Log, slog.Default()).With("guild", guildID)
	w := &Worker{cmds: make(chan command), done: make(chan struct{})}
	g := &guildPlayer{guildID: guildID, d: d}
	go func() {
		defer close(w.done)
		g.run(ctx, w.cmds)
	}()
	return w
}

// Enqueue adds t to the end of the queue, joining channelID first if not in voice.
// It returns the entry's id and its 1-based queue position, or 0 if it started playing now.
func (w *Worker) Enqueue(ctx context.Context, channelID snowflake.ID, t search.Track, requestedBy snowflake.ID) (id uint64, pos int, err error) {
	err = w.do(ctx, func(ctx context.Context, g *guildPlayer) error {
		if g.conn == nil {
			jctx, cancel := context.WithCancel(ctx)
			timer := g.d.Clock.AfterFunc(joinTimeout, cancel)
			conn, err := g.d.Voice.Join(jctx, g.guildID, channelID)
			timer.Stop()
			cancel()
			if err != nil {
				return err
			}
			g.conn, g.voiceChannelID = conn, channelID
		}
		g.nextID++
		id = g.nextID
		g.queue = append(g.queue, QueueEntry{ID: id, Track: t, RequestedBy: requestedBy, AddedAt: g.d.Clock.Now()})
		pos = len(g.queue)
		if g.nowPlaying == nil {
			pos = 0
			g.next(ctx)
		}
		return nil
	})
	return id, pos, err
}

// Replace swaps the track of queued entry id in place. ErrStale if it's no longer queued.
func (w *Worker) Replace(ctx context.Context, id uint64, t search.Track) error {
	// The playing entry also counts as stale until PLAN 2.15 restarts it with the replacement.
	return w.do(ctx, func(_ context.Context, g *guildPlayer) error { return replace(g.queue, id, t) })
}

// Move puts the entry at 1-based queue position from at position to.
func (w *Worker) Move(ctx context.Context, from, to int) error {
	return w.do(ctx, func(_ context.Context, g *guildPlayer) (err error) {
		g.queue, err = move(g.queue, from, to)
		return err
	})
}

// Swap exchanges the entries at 1-based queue positions a and b.
func (w *Worker) Swap(ctx context.Context, a, b int) error {
	return w.do(ctx, func(_ context.Context, g *guildPlayer) error { return swap(g.queue, a, b) })
}

// do runs f on the worker goroutine and returns its error.
func (w *Worker) do(ctx context.Context, f func(context.Context, *guildPlayer) error) error {
	reply := make(chan error, 1)
	select {
	case w.cmds <- func(ctx context.Context, g *guildPlayer) { reply <- f(ctx, g) }:
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return ErrStopped
	}
	// Once sent, wait for f even if ctx ends: f writes the caller's results.
	select {
	case err := <-reply:
		return err
	case <-w.done:
		return ErrStopped
	}
}

// packet is one stream result; a non-nil err ends the stream.
type packet struct {
	data []byte
	err  error
}

// playback is the open stream of nowPlaying.
type playback struct {
	cancel context.CancelFunc
	pkts   <-chan packet
	sent   int // packets written to voice, counting ones skipped on a retry
}

func (g *guildPlayer) run(ctx context.Context, cmds <-chan command) {
	defer func() {
		g.stopStream()
		if g.conn != nil {
			if err := g.conn.Close(context.WithoutCancel(ctx)); err != nil {
				g.d.Log.Warn("leaving voice", "err", err)
			}
		}
	}()
	for {
		var pkts <-chan packet
		if g.play != nil {
			pkts = g.play.pkts
		}
		select {
		case <-ctx.Done():
			return
		case c := <-cmds:
			c(ctx, g)
		case p := <-pkts:
			g.onPacket(ctx, p)
		}
	}
}

func (g *guildPlayer) onPacket(ctx context.Context, p packet) {
	if ctx.Err() != nil {
		return // shutting down: don't retry or skip through the queue
	}
	switch {
	case p.err == nil:
		// A write error means voice dropped; PLAN 2.10 reconnects on Disconnected.
		_ = g.conn.WriteOpus(p.data)
		g.play.sent++
		return
	case errors.Is(p.err, io.EOF):
		g.stopStream()
		g.finish(ctx)
	default:
		g.fail(ctx, p.err)
	}
	g.next(ctx)
}

// next starts the first queued entry if nothing is playing.
func (g *guildPlayer) next(ctx context.Context) {
	if g.nowPlaying != nil || len(g.queue) == 0 {
		return
	}
	e := g.queue[0]
	g.queue = slices.Delete(g.queue, 0, 1)
	g.nowPlaying, g.startedAt, g.retried = &e, g.d.Clock.Now(), false
	g.emit(EventStarted, nil)
	g.open(ctx, 0)
}

// open starts streaming nowPlaying in a pump goroutine, dropping its first skip packets.
func (g *guildPlayer) open(ctx context.Context, skip int) {
	sctx, cancel := context.WithCancel(ctx)
	pkts := make(chan packet)
	go pump(sctx, g.d.Streamer, g.d.Clock, g.nowPlaying.Track.Audio, skip, pkts)
	g.play = &playback{cancel: cancel, pkts: pkts, sent: skip}
}

// fail handles a stream error on nowPlaying: retry once with a fresh stream (Open re-resolves
// the URL), resuming where it broke; otherwise skip it (SPEC §7.4 step 4).
func (g *guildPlayer) fail(ctx context.Context, err error) {
	sent := g.play.sent
	g.stopStream()
	if !g.retried {
		g.retried = true
		g.d.Log.Info("stream failed, retrying", "title", g.nowPlaying.Track.Title, "err", err)
		g.open(ctx, sent)
		return
	}
	g.d.Log.Warn("skipping track", "title", g.nowPlaying.Track.Title, "err", err)
	g.emit(EventSkipped, err)
	g.finish(ctx)
}

// finish records nowPlaying in history and clears it.
func (g *guildPlayer) finish(ctx context.Context) {
	e := g.nowPlaying
	h := store.HistoryEntry{
		GuildID:     g.guildID,
		Title:       e.Track.Title,
		Artist:      e.Track.Artist,
		SourceURL:   e.Track.Audio.URL,
		RequestedBy: e.RequestedBy,
		PlayedAt:    g.startedAt,
	}
	if e.Track.Catalog != nil {
		h.CatalogID = e.Track.Catalog.ID
	}
	if err := g.d.Store.AddHistory(ctx, h); err != nil {
		g.d.Log.Warn("writing history", "err", err)
	}
	g.nowPlaying = nil
}

func (g *guildPlayer) stopStream() {
	if g.play != nil {
		g.play.cancel()
		g.play = nil
	}
}

func (g *guildPlayer) emit(k EventKind, err error) {
	if g.d.OnEvent != nil {
		g.d.OnEvent(Event{GuildID: g.guildID, Kind: k, Entry: *g.nowPlaying, Err: err})
	}
}

// pump opens ref and sends its packets to out, ending with one error (io.EOF at the end).
// It owns the source and runs off the worker goroutine, so a slow stream never blocks
// commands; a watchdog turns an Open or NextPacket that hangs into errStalled.
// It returns without sending once stop ends.
func pump(stop context.Context, st Streamer, clk clock.Clock, ref search.AudioRef, skip int, out chan<- packet) {
	ctx, cancel := context.WithCancelCause(stop)
	defer cancel(nil)
	watch := func(d time.Duration) clock.Timer { return clk.AfterFunc(d, func() { cancel(errStalled) }) }
	send := func(p packet) bool {
		if p.err != nil && context.Cause(ctx) == errStalled {
			p.err = errStalled
		}
		select {
		case out <- p:
			return true
		case <-stop.Done():
			return false
		}
	}

	t := watch(openTimeout)
	src, err := st.Open(ctx, ref)
	t.Stop()
	if err != nil {
		send(packet{err: err})
		return
	}
	defer src.Close()
	for {
		t = watch(stallTimeout)
		b, err := src.NextPacket()
		t.Stop()
		switch {
		case err != nil:
			send(packet{err: err})
			return
		case skip > 0:
			skip--
		case !send(packet{data: b}):
			return
		}
	}
}
