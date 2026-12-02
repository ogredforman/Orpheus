package player

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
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

	reconnectTries = 3           // voice rejoin attempts after a drop (SPEC §7.4 step 5)
	reconnectBase  = time.Second // wait before the first try, doubling before each later one

	defaultAloneTimeout = 2 * time.Minute // SPEC §7.4 step 7; GuildSettings may override
	defaultIdleTimeout  = 5 * time.Minute

	frame = 20 * time.Millisecond // one Opus packet
	// gapMin is the longest wait for a packet (source) or for voice to take one before it
	// counts as an audible gap: voice buffers about 60 ms, so a logged gap is ~60 ms more than the silence.
	gapMin = 100 * time.Millisecond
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
	g := &guildPlayer{guildID: guildID, d: d, wake: make(chan struct{}, 1)}
	go func() {
		defer close(w.done)
		g.run(ctx, w.cmds)
	}()
	return w
}

// Enqueue adds t to the end of the queue, joining channelID first if not in voice.
// It returns the entry's id and its 1-based queue position, or 0 if it started playing now.
func (w *Worker) Enqueue(ctx context.Context, channelID snowflake.ID, t search.Track, requestedBy snowflake.ID) (id uint64, pos int, err error) {
	tm, timed := ctx.Value(timingKey{}).(timing)
	err = w.do(ctx, func(ctx context.Context, g *guildPlayer) error {
		if err := g.join(ctx, channelID); err != nil {
			return err
		}
		g.nextID++
		id = g.nextID
		g.queue = append(g.queue, QueueEntry{ID: id, Track: t, RequestedBy: requestedBy, AddedAt: g.d.Clock.Now()})
		pos = len(g.queue)
		g.next(ctx)
		if g.nowPlaying != nil && g.nowPlaying.ID == id { // not while voice is reconnecting
			pos = 0
			if timed { // a queued entry's wait would be mostly queue time, so only this case is timed
				tm.id, tm.joined = id, g.d.Clock.Now()
				g.timing = &tm
			}
		}
		return nil
	})
	return id, pos, err
}

// Join joins channelID if the worker isn't in voice yet, so /play can join while it searches
// (SPEC §9 Latency). With nothing queued, the idle timeout leaves again.
func (w *Worker) Join(ctx context.Context, channelID snowflake.ID) error {
	return w.do(ctx, func(ctx context.Context, g *guildPlayer) error { return g.join(ctx, channelID) })
}

// join joins channelID unless already in voice or rejoining (a queued entry then just waits).
func (g *guildPlayer) join(ctx context.Context, channelID snowflake.ID) error {
	if g.conn != nil || g.rejoin != nil {
		return nil
	}
	conn, err := joinVoice(ctx, g.d.Voice, g.d.Clock, g.guildID, channelID)
	if err != nil {
		return err
	}
	g.conn, g.voiceChannelID = conn, channelID
	g.joinedAt = g.d.Clock.Now()
	return nil
}

// Replace swaps the track of entry id in place; if it's playing, playback restarts with t
// (SPEC §7.3). ErrStale if it already played or was removed.
func (w *Worker) Replace(ctx context.Context, id uint64, t search.Track) error {
	return w.do(ctx, func(ctx context.Context, g *guildPlayer) error {
		if g.nowPlaying == nil || g.nowPlaying.ID != id {
			return replace(g.queue, id, t)
		}
		g.nowPlaying.Track = t
		g.startedAt, g.retried, g.resume, g.paused = g.d.Clock.Now(), false, 0, false // the new song plays at once
		g.emit(EventStarted, nil)
		if g.play != nil { // while voice reconnects there's no stream; onRejoin opens t from the start
			g.stopStream()
			g.open(ctx, 0)
		}
		return nil
	})
}

// Entry returns the entry with id and its 1-based queue position (0 while it's playing), or
// ErrStale if it already played or was removed.
func (w *Worker) Entry(ctx context.Context, id uint64) (e QueueEntry, pos int, err error) {
	err = w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		if g.nowPlaying != nil && g.nowPlaying.ID == id {
			e = *g.nowPlaying
			return nil
		}
		i := slices.IndexFunc(g.queue, func(q QueueEntry) bool { return q.ID == id })
		if i < 0 {
			return ErrStale
		}
		e, pos = g.queue[i], i+1
		return nil
	})
	return e, pos, err
}

// Queue returns a copy of the playing entry (nil when idle) and the entries waiting after it.
func (w *Worker) Queue(ctx context.Context) (now *QueueEntry, queue []QueueEntry, err error) {
	err = w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		if g.nowPlaying != nil {
			e := *g.nowPlaying
			now = &e
		}
		queue = slices.Clone(g.queue)
		return nil
	})
	return now, queue, err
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

// Remove takes the entry at 1-based queue position pos out of the queue and returns it.
func (w *Worker) Remove(ctx context.Context, pos int) (QueueEntry, error) {
	var e QueueEntry
	err := w.do(ctx, func(_ context.Context, g *guildPlayer) (err error) {
		g.queue, e, err = remove(g.queue, pos)
		return err
	})
	return e, err
}

// Clear empties the queue (not the playing entry) and returns how many entries it removed.
func (w *Worker) Clear(ctx context.Context) (int, error) {
	var n int
	err := w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		n, g.queue = len(g.queue), nil
		return nil
	})
	return n, err
}

// Shuffle reorders the queue (not the playing entry) with shuffle, which has rand.Shuffle's shape,
// and returns the queue's length.
func (w *Worker) Shuffle(ctx context.Context, shuffle func(n int, swap func(i, j int))) (int, error) {
	var n int
	err := w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		n = len(g.queue)
		shuffle(n, func(i, j int) { g.queue[i], g.queue[j] = g.queue[j], g.queue[i] })
		return nil
	})
	return n, err
}

// Pause stops sending nowPlaying's audio where it is; ErrNotPlaying if nothing is playing.
// The stream waits; if its source times out meanwhile, the usual retry resumes it.
func (w *Worker) Pause(ctx context.Context) error {
	return w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		if g.nowPlaying == nil {
			return ErrNotPlaying
		}
		if !g.paused {
			g.paused = true
			g.emit(EventPaused, nil)
		}
		return nil
	})
}

// Resume continues a paused nowPlaying; ErrNotPlaying if nothing is playing. The retry is
// renewed, since the idle source may have timed out during the pause.
func (w *Worker) Resume(ctx context.Context) error {
	return w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		if g.nowPlaying == nil {
			return ErrNotPlaying
		}
		if g.paused {
			g.paused, g.retried = false, false
			if g.play != nil {
				g.play.last = time.Time{} // the pause isn't a gap
			}
			g.emit(EventResumed, nil)
		}
		return nil
	})
}

// Skip ends nowPlaying (recording it in history; under queue loop it goes to the back of the
// queue) and starts the next entry; ErrNotPlaying if nothing is playing.
func (w *Worker) Skip(ctx context.Context) error {
	return w.do(ctx, func(ctx context.Context, g *guildPlayer) error {
		if g.nowPlaying == nil {
			return ErrNotPlaying
		}
		e := *g.nowPlaying
		g.stopStream()
		g.finish(ctx)
		if g.loop == LoopQueue { // a skipped song stays in the loop; under track loop it's dropped
			g.queue = append(g.queue, e)
		}
		g.advance(ctx)
		return nil
	})
}

// SetLoop sets what plays again when a song ends, until the worker leaves voice;
// ErrNotPlaying if not in voice.
func (w *Worker) SetLoop(ctx context.Context, mode LoopMode) error {
	return w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		if g.conn == nil && g.rejoin == nil {
			return ErrNotPlaying
		}
		if g.loop != mode {
			g.loop = mode
			if g.nowPlaying != nil { // else the next EventStarted carries it
				g.emit(EventLoop, nil)
			}
		}
		return nil
	})
}

// Stop ends playback, clears the queue, and leaves voice, reporting EventLeft with
// ErrUserStopped; ErrNotPlaying if not in voice.
func (w *Worker) Stop(ctx context.Context) error {
	return w.do(ctx, func(ctx context.Context, g *guildPlayer) error {
		if g.conn == nil && g.rejoin == nil {
			return ErrNotPlaying
		}
		g.leave(ctx, ErrUserStopped)
		return nil
	})
}

// Done is closed once the worker has stopped (after its ctx is cancelled and it has left voice).
func (w *Worker) Done() <-chan struct{} { return w.done }

// SetAlone tells the worker whether its voice channel has no non-bot users; while it has none,
// the alone-timeout runs (SPEC §7.4 step 7). The bot calls it on voice-state changes.
func (w *Worker) SetAlone(ctx context.Context, alone bool) error {
	return w.do(ctx, func(_ context.Context, g *guildPlayer) error {
		g.alone = alone
		return nil
	})
}

// do runs f on the worker goroutine and returns its error, or ErrCrashed if f panicked.
func (w *Worker) do(ctx context.Context, f func(context.Context, *guildPlayer) error) error {
	reply := make(chan error, 1)
	cmd := func(ctx context.Context, g *guildPlayer) {
		err := ErrCrashed
		defer func() { reply <- err }() // runs even if f panics
		err = f(ctx, g)
	}
	select {
	case w.cmds <- cmd:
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

// timing is when a /play request started and finished searching, carried on the ctx passed to
// Enqueue (SPEC §9 Latency).
type timing struct {
	id                      uint64
	start, searched, joined time.Time
}

type timingKey struct{}

// WithTiming marks ctx as a /play request that started at start and finished its search at
// searched. If Enqueue starts that song at once, the worker logs one "play timing" line on its
// first packet.
func WithTiming(ctx context.Context, start, searched time.Time) context.Context {
	return context.WithValue(ctx, timingKey{}, timing{start: start, searched: searched})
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
	sent   int       // packets written to voice, counting ones skipped on a retry
	last   time.Time // when the last write returned; zero before the first and after a resume
}

// prepared is the stream opened for queue entry id while the entry before it plays.
type prepared struct {
	id   uint64
	ref  search.AudioRef // the entry's audio when opened; a Replace makes it stale
	play *playback
}

// joinResult is the outcome of a voice reconnect.
type joinResult struct {
	conn VoiceConn
	err  error
}

// rejoin is a voice reconnect in progress.
type rejoin struct {
	cancel context.CancelFunc
	result <-chan joinResult
}

func (g *guildPlayer) run(ctx context.Context, cmds <-chan command) {
	defer g.protect(func() { g.leave(ctx, nil) })
	for {
		var pkts <-chan packet
		if g.play != nil && !g.paused {
			pkts = g.play.pkts
		}
		var disc <-chan error
		if g.conn != nil {
			disc = g.conn.Disconnected()
		}
		var rejoined <-chan joinResult
		if g.rejoin != nil {
			rejoined = g.rejoin.result
		}
		select {
		case <-ctx.Done():
			return
		case c := <-cmds:
			g.step(ctx, func() { c(ctx, g) })
		case p := <-pkts:
			g.step(ctx, func() { g.onPacket(ctx, p) })
		case err := <-disc:
			g.step(ctx, func() { g.onDisconnect(ctx, err) })
		case r := <-rejoined:
			g.step(ctx, func() { g.onRejoin(ctx, r) })
		case <-g.wake:
			g.step(ctx, func() { g.checkTimeouts(ctx) })
		}
	}
}

// step runs f and then updates the timeouts. A panic is recovered: the worker leaves voice,
// reports ErrCrashed, and starts over with a fresh state (SPEC §7.4 step 6).
func (g *guildPlayer) step(ctx context.Context, f func()) {
	if g.protect(func() { f(); g.prepare(ctx); g.updateTimers(ctx) }) {
		g.protect(func() { g.leave(ctx, ErrCrashed) })
		g.reset()
	}
}

// protect runs f, recovering and logging a panic; it reports whether f panicked.
func (g *guildPlayer) protect(f func()) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			g.d.Log.Error("guild worker panic", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	f()
	return false
}

// leave stops playback, leaves voice, and clears the queue, reporting why unless why is nil.
func (g *guildPlayer) leave(ctx context.Context, why error) {
	g.stopStream()
	connected := g.conn != nil
	if connected {
		if err := g.conn.Close(context.WithoutCancel(ctx)); err != nil {
			g.d.Log.Warn("leaving voice", "err", err)
		}
		g.conn = nil
	}
	if why != nil || connected {
		args := []any{"reason", leaveReason(why)}
		if why != nil {
			args = append(args, "detail", why)
		}
		g.d.Log.Info("Left voice.", args...)
	}
	if why != nil {
		g.emit(EventLeft, why)
	}
	g.reset()
}

// leaveReason is a short log label for why the worker left voice; nil means it was shut down.
func leaveReason(why error) string {
	switch why {
	case nil:
		return "shutdown"
	case ErrUserStopped:
		return "stop"
	case ErrIdle:
		return "idle"
	case ErrAlone:
		return "alone"
	case ErrDisconnected:
		return "disconnected"
	case ErrVoiceLost:
		return "voice_lost"
	}
	return "error"
}

// reset drops all playback state except entry ids, which keep counting so old ids never match.
// It can't panic, so it is safe after a recovered one.
func (g *guildPlayer) reset() {
	g.stopStream()
	g.dropPrepared()
	if g.rejoin != nil {
		g.rejoin.cancel()
	}
	*g = guildPlayer{guildID: g.guildID, d: g.d, nextID: g.nextID, wake: g.wake}
}

// onDisconnect starts rejoining the voice channel after Discord dropped the connection,
// pausing nowPlaying at the packet it reached.
func (g *guildPlayer) onDisconnect(ctx context.Context, err error) {
	if errors.Is(err, ErrDisconnected) {
		g.dropped(err, false)
		g.leave(ctx, ErrDisconnected) // someone removed the bot on purpose: don't come back
		return
	}
	g.dropped(err, true)
	g.resume = 0
	if g.play != nil {
		g.resume = g.play.sent
	}
	g.stopStream()
	rctx, cancel := context.WithCancel(ctx)
	result := make(chan joinResult)
	g.rejoin = &rejoin{cancel: cancel, result: result}
	go reconnect(rctx, g.d, g.guildID, g.voiceChannelID, g.conn, result)
	g.conn = nil
}

// dropped logs one Warn line with what's needed to work out a voice drop afterwards: the error
// chain (with the gateway close code when there was one), what was playing and where, and how
// long since joining and since the last packet went out.
func (g *guildPlayer) dropped(err error, rejoin bool) {
	now := g.d.Clock.Now()
	since := func(t time.Time) time.Duration {
		if t.IsZero() {
			return 0
		}
		return now.Sub(t).Round(time.Millisecond)
	}
	track, at := "", time.Duration(0)
	if g.nowPlaying != nil {
		track = g.nowPlaying.Track.Title
		if g.play != nil {
			at = time.Duration(g.play.sent) * frame
		}
	}
	g.d.Log.Warn("Voice dropped.", "guild", g.guildID, "channel", g.voiceChannelID, "err", err, "rejoin", rejoin,
		"track", track, "at", at, "since_join", since(g.joinedAt), "since_packet", since(g.sentAt))
}

// onRejoin resumes playback on the new connection, or gives up after the last failed try.
func (g *guildPlayer) onRejoin(ctx context.Context, r joinResult) {
	g.rejoin.cancel()
	g.rejoin = nil
	if r.err != nil {
		g.d.Log.Warn("voice reconnect failed", "err", r.err)
		g.leave(ctx, ErrVoiceLost)
		return
	}
	g.conn = r.conn
	g.joinedAt = g.d.Clock.Now()
	g.d.Log.Debug("Rejoined voice.", "guild", g.guildID, "channel", g.voiceChannelID)
	if g.nowPlaying != nil {
		g.open(ctx, g.resume)
		return
	}
	g.next(ctx)
}

// updateTimers arms or clears the idle and alone timeouts after each step.
func (g *guildPlayer) updateTimers(ctx context.Context) {
	in := g.conn != nil
	g.idleAt = g.arm(ctx, in && g.nowPlaying == nil && len(g.queue) == 0, g.idleAt, defaultIdleTimeout,
		func(s store.GuildSettings) time.Duration { return s.IdleTimeout })
	g.aloneAt = g.arm(ctx, in && g.alone, g.aloneAt, defaultAloneTimeout,
		func(s store.GuildSettings) time.Duration { return s.AloneTimeout })
}

// arm returns a timeout's deadline: zero while its condition is off, unchanged while it stays on,
// and now plus the guild's setting (or def) when it turns on, with a timer to wake the worker then.
func (g *guildPlayer) arm(ctx context.Context, on bool, at time.Time, def time.Duration, setting func(store.GuildSettings) time.Duration) time.Time {
	switch {
	case !on:
		return time.Time{}
	case !at.IsZero():
		return at
	}
	d := def
	if s, err := g.d.Store.GuildSettings(ctx, g.guildID); err != nil {
		g.d.Log.Warn("reading guild settings, using the default timeout", "err", err)
	} else if v := setting(s); v > 0 {
		d = v
	}
	// Deadline before timer, so the wake never lands before the deadline it checks.
	// A stale wake (the condition ended meanwhile) is harmless: checkTimeouts re-checks deadlines.
	deadline := g.d.Clock.Now().Add(d)
	wake := g.wake
	g.d.Clock.AfterFunc(d, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	return deadline
}

// checkTimeouts leaves voice if the alone or idle deadline has passed.
func (g *guildPlayer) checkTimeouts(ctx context.Context) {
	now := g.d.Clock.Now()
	switch {
	case !g.aloneAt.IsZero() && !now.Before(g.aloneAt):
		g.leave(ctx, ErrAlone)
	case !g.idleAt.IsZero() && !now.Before(g.idleAt):
		g.leave(ctx, ErrIdle)
	}
}

func (g *guildPlayer) onPacket(ctx context.Context, p packet) {
	if ctx.Err() != nil {
		return // shutting down: don't retry or skip through the queue
	}
	switch {
	case p.err == nil:
		// A write error means voice dropped; Disconnected reports it and run reconnects.
		arrived := g.d.Clock.Now()
		if !g.play.last.IsZero() {
			g.gap("source", arrived.Sub(g.play.last))
		}
		_ = g.conn.WriteOpus(p.data)
		g.play.last = g.d.Clock.Now()
		g.sentAt = g.play.last
		g.gap("voice", g.play.last.Sub(arrived))
		g.play.sent++
		if t := g.timing; t != nil {
			g.timing = nil
			if g.nowPlaying != nil && t.id == g.nowPlaying.ID { // else it was skipped or replaced before playing
				now := g.d.Clock.Now()
				ms := func(d time.Duration) time.Duration { return d.Round(time.Millisecond) }
				g.d.Log.Info("play timing", "search", ms(t.searched.Sub(t.start)), "join", ms(t.joined.Sub(t.searched)),
					"first_audio", ms(now.Sub(t.joined)), "total", ms(now.Sub(t.start)))
			}
		}
		return
	case errors.Is(p.err, io.EOF):
		e, played := *g.nowPlaying, g.play.sent > 0 // sent counts from the song's start, across retries
		g.stopStream()
		g.finish(ctx)
		if played { // a stream that ends at once would otherwise loop back to back
			g.requeue(e)
		}
	default:
		g.fail(ctx, p.err)
	}
	g.advance(ctx)
}

// gap logs a mid-track silence of d when it's long enough to hear; side is what ran dry:
// "source" (no packet from the stream in time) or "voice" (packets waiting but not taken).
func (g *guildPlayer) gap(side string, d time.Duration) {
	if d <= gapMin {
		return
	}
	g.d.Log.Warn("audio gap", "side", side, "gap", d.Round(time.Millisecond),
		"at", time.Duration(g.play.sent)*frame, "track", g.nowPlaying.Track.Title)
}

// advance starts the next entry, or reports EventFinished when the queue has run out.
func (g *guildPlayer) advance(ctx context.Context) {
	g.next(ctx)
	if g.nowPlaying == nil && len(g.queue) == 0 {
		g.emit(EventFinished, nil)
	}
}

// requeue puts e, which just ended, back in the queue as the loop mode says. It keeps its id,
// so the stream prepare opened for it still matches.
func (g *guildPlayer) requeue(e QueueEntry) {
	switch g.loop {
	case LoopTrack:
		g.queue = slices.Insert(g.queue, 0, e)
	case LoopQueue:
		g.queue = append(g.queue, e)
	}
}

// upcoming is the entry that plays when nowPlaying ends: nowPlaying again under track loop (or
// under queue loop with nothing queued), else the first queued entry.
func (g *guildPlayer) upcoming() (QueueEntry, bool) {
	switch {
	case g.nowPlaying != nil && (g.loop == LoopTrack || g.loop == LoopQueue && len(g.queue) == 0):
		return *g.nowPlaying, true
	case len(g.queue) > 0:
		return g.queue[0], true
	}
	return QueueEntry{}, false
}

// next starts the first queued entry if nothing is playing and voice is connected.
func (g *guildPlayer) next(ctx context.Context) {
	if g.nowPlaying != nil || len(g.queue) == 0 || g.conn == nil {
		return
	}
	e := g.queue[0]
	g.queue = slices.Delete(g.queue, 0, 1)
	g.nowPlaying, g.startedAt, g.retried, g.paused = &e, g.d.Clock.Now(), false, false
	g.emit(EventStarted, nil)
	if p := g.pre; p != nil && p.id == e.ID && p.ref == e.Track.Audio {
		g.play, g.pre = p.play, nil // already open: the switch has no gap
		return
	}
	g.open(ctx, 0)
}

// open starts streaming nowPlaying, dropping its first skip packets.
func (g *guildPlayer) open(ctx context.Context, skip int) {
	g.play = g.stream(ctx, g.nowPlaying.Track.Audio, skip)
}

// stream starts a pump goroutine for ref, dropping its first skip packets.
func (g *guildPlayer) stream(ctx context.Context, ref search.AudioRef, skip int) *playback {
	sctx, cancel := context.WithCancel(ctx)
	pkts := make(chan packet)
	go pump(sctx, g.d.Streamer, g.d.Clock, ref, skip, pkts)
	return &playback{cancel: cancel, pkts: pkts, sent: skip}
}

// prepare keeps the upcoming entry's stream open while something plays, so the next song
// starts without waiting for yt-dlp/ffmpeg (SPEC §9 Latency). A prepared stream that no longer
// matches the upcoming entry (move, swap, replace, skip, loop change) is closed and replaced.
func (g *guildPlayer) prepare(ctx context.Context) {
	e, ok := g.upcoming()
	want := g.nowPlaying != nil && ok
	if p := g.pre; p != nil && (!want || p.id != e.ID || p.ref != e.Track.Audio) {
		g.dropPrepared()
	}
	if want && g.pre == nil {
		g.pre = &prepared{id: e.ID, ref: e.Track.Audio, play: g.stream(ctx, e.Track.Audio, 0)}
	}
}

// dropPrepared closes the prepared stream: its pump returns and closes the source.
func (g *guildPlayer) dropPrepared() {
	if g.pre != nil {
		g.pre.play.cancel()
		g.pre = nil
	}
}

// fail handles a stream error on nowPlaying: retry once with a fresh stream, resuming where it
// broke; otherwise skip it (SPEC §7.4 step 4). The retry drops the direct Stream URL, so Open
// re-resolves the link through yt-dlp.
func (g *guildPlayer) fail(ctx context.Context, err error) {
	sent := g.play.sent
	g.stopStream()
	if !g.retried {
		g.retried = true
		g.nowPlaying.Track.Audio.Stream = ""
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
	if g.d.OnEvent == nil {
		return
	}
	e := Event{GuildID: g.guildID, Kind: k, Err: err, Position: time.Duration(g.resume) * frame, Paused: g.paused, Loop: g.loop}
	if g.nowPlaying != nil {
		e.Entry = *g.nowPlaying
	}
	if g.play != nil {
		e.Position = time.Duration(g.play.sent) * frame
	}
	g.d.OnEvent(e)
}

// joinVoice joins channelID, giving up after joinTimeout.
func joinVoice(ctx context.Context, v Voice, clk clock.Clock, guildID, channelID snowflake.ID) (VoiceConn, error) {
	jctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := clk.AfterFunc(joinTimeout, cancel)
	defer t.Stop()
	return v.Join(jctx, guildID, channelID)
}

// reconnect closes the dropped connection old and rejoins channelID, waiting reconnectBase
// (doubling each time) before each of reconnectTries tries (SPEC §7.4 step 5). It sends one
// result to out unless ctx ends first, in which case it closes any connection it made.
func reconnect(ctx context.Context, d Deps, guildID, channelID snowflake.ID, old VoiceConn, out chan<- joinResult) {
	var r joinResult
	defer func() {
		if p := recover(); p != nil {
			d.Log.Error("voice reconnect panic", "panic", p, "stack", string(debug.Stack()))
			r = joinResult{err: fmt.Errorf("voice reconnect panicked: %v", p)}
		}
		select {
		case out <- r:
		case <-ctx.Done():
			if r.conn != nil {
				_ = r.conn.Close(context.WithoutCancel(ctx))
			}
		}
	}()
	if err := old.Close(ctx); err != nil {
		d.Log.Debug("closing dropped voice connection", "err", err)
	}
	for i := range reconnectTries {
		if !sleep(ctx, d.Clock, reconnectBase<<i) {
			r.err = ctx.Err()
			return
		}
		if r.conn, r.err = joinVoice(ctx, d.Voice, d.Clock, guildID, channelID); r.err == nil {
			return
		}
		d.Log.Info("voice reconnect try failed", "try", i+1, "err", r.err)
	}
}

// sleep waits d on clk; it reports false if ctx ended first.
func sleep(ctx context.Context, clk clock.Clock, d time.Duration) bool {
	done := make(chan struct{})
	t := clk.AfterFunc(d, func() { close(done) })
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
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
	// A panic in Streamer code is a stream error: the track is retried, then skipped.
	defer func() {
		if r := recover(); r != nil {
			send(packet{err: fmt.Errorf("audio stream crashed: %v", r)})
		}
	}()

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
