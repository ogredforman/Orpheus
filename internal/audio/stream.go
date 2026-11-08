package audio

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4/pkg/media/oggreader"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/search"
)

// loudnorm is ffmpeg's single-pass EBU R128 filter, targeting -16 LUFS integrated loudness
// (SPEC §7.4 step 2).
const loudnorm = "loudnorm=I=-16:TP=-1.5:LRA=11"

// waitDelay bounds how long Wait waits for pipes held open by grandchildren (yt-dlp's Deno)
// after a process is killed.
const waitDelay = 5 * time.Second

// errClosed is returned by NextPacket after Close.
var errClosed = errors.New("audio stream closed")

// Streamer is the real player.Streamer: ffmpeg normalizes loudness and encodes Opus in Ogg, read
// as 20 ms packets. Its input is the AudioRef's direct Stream URL when it has one, fetched in Go
// with Range requests (see fetch), else yt-dlp's download of the URL (SPEC §7.4 step 2). Audio
// only passes through pipes and is never written to disk (SPEC §5 "Streams, not files"). Empty
// paths run the tool from PATH. It is safe for concurrent use.
type Streamer struct {
	YtDlp  string       // yt-dlp executable
	Deno   string       // Deno executable for YouTube's JS challenges
	FFmpeg string       // ffmpeg executable
	Log    *slog.Logger // nil = slog.Default()
	HTTP   *http.Client // fetches direct Stream URLs; nil = http.DefaultClient
	Clock  clock.Clock  // stall timer and retry backoff of a direct fetch; nil = clock.Real()
	Route  *Route       // adds --force-ipv4 to yt-dlp when IPv6 is broken; nil adds nothing
}

var _ player.Streamer = (*Streamer)(nil)

// Open starts the pipeline and reads the Ogg header, so a dead source URL fails here. A direct
// Stream that fails before the header (expired, refused, unsupported) falls back to yt-dlp.
// Open has no deadline of its own: ctx must carry one, or a stalled download blocks Open until it
// ends. The processes are killed when the source is closed or ctx is cancelled.
func (s *Streamer) Open(ctx context.Context, ref search.AudioRef) (player.OpusSource, error) {
	if ref.Stream != "" {
		src, err := s.start(ctx, "", ref.Stream)
		if err == nil || ctx.Err() != nil {
			return src, err
		}
		cmp.Or(s.Log, slog.Default()).Debug("Direct audio stream failed, using yt-dlp.", "url", ref.URL, "error", err)
	}
	return s.start(ctx, ref.URL, "")
}

// start runs ffmpeg on the direct URL fetched in Go, or when direct is "" on yt-dlp's download
// of link. Either way ffmpeg reads stdin and never touches the network.
func (s *Streamer) start(ctx context.Context, link, direct string) (player.OpusSource, error) {
	pctx, cancel := context.WithCancel(ctx)
	p := &pipeline{parent: ctx, cancel: cancel}
	p.ff = exec.CommandContext(pctx, cmp.Or(s.FFmpeg, "ffmpeg"), ffmpegArgs()...)
	p.ff.Stderr, p.ff.WaitDelay = &p.ffErr, waitDelay

	// An os.Pipe the parent closes its read end of after start, so if ffmpeg dies the writer
	// (yt-dlp or fetch) gets a broken pipe.
	pr, pw, err := os.Pipe()
	if err != nil {
		cancel()
		return nil, err
	}
	p.ff.Stdin = pr
	if direct == "" {
		p.yt = exec.CommandContext(pctx, cmp.Or(s.YtDlp, "yt-dlp"), streamArgs(s.Deno, link, s.Route.args()...)...)
		p.yt.Stderr, p.yt.WaitDelay, p.yt.Stdout = &p.ytErr, waitDelay, pw
	}
	out, err := p.ff.StdoutPipe()
	if err != nil {
		cancel()
		pr.Close()
		pw.Close()
		return nil, err
	}
	if err := p.ff.Start(); err != nil {
		cancel()
		pr.Close()
		pw.Close()
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	pr.Close()
	if p.yt != nil {
		err := p.yt.Start()
		pw.Close()
		if err != nil {
			cancel()
			p.ff.Wait()
			return nil, fmt.Errorf("start yt-dlp: %w", err)
		}
	} else {
		p.fetched = make(chan struct{})
		client, clk := cmp.Or(s.HTTP, http.DefaultClient), s.Clock
		if clk == nil {
			clk = clock.Real()
		}
		go func() {
			defer close(p.fetched)
			p.fetchErr = fetch(pctx, client, clk, direct, pw)
			pw.Close() // EOF ends ffmpeg's input
		}()
	}

	src, err := newOggSource(out, p.wait, cancel)
	if err != nil {
		cancel()
		if werr := p.wait(); werr != nil {
			return nil, werr
		}
		return nil, err
	}
	return src, nil
}

// streamArgs are yt-dlp's arguments to write the best audio format of url to stdout, with extra
// flags before the output options.
func streamArgs(deno, url string, extra ...string) []string {
	args := []string{"--ignore-config", "--no-warnings", "-q", "--no-playlist", "-f", "bestaudio/best"}
	if deno != "" {
		args = append(args, "--js-runtimes", "deno:"+deno)
	}
	args = append(args, extra...)
	return append(args, "-o", "-", "--", url)
}

// ffmpegArgs read any audio on stdin and write 48 kHz stereo Opus in Ogg to stdout.
// -page_duration 20000 puts exactly one 20 ms packet in each Ogg page, since pion's oggreader
// returns whole page payloads.
func ffmpegArgs() []string {
	return []string{"-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-af", loudnorm, "-c:a", "libopus", "-b:a", "128k", "-ar", "48000", "-ac", "2",
		"-frame_duration", "20", "-page_duration", "20000", "-f", "ogg", "pipe:1"}
}

// pipeline is the running ffmpeg and what feeds it: yt-dlp, or for a direct URL the fetch goroutine.
type pipeline struct {
	parent       context.Context
	cancel       context.CancelFunc
	yt, ff       *exec.Cmd // yt is nil for a direct URL
	ytErr, ffErr bytes.Buffer
	fetched      chan struct{} // closed when fetch returns; nil for yt-dlp
	fetchErr     error         // read after fetched is closed

	once sync.Once
	err  error
}

// wait waits for both processes once and reports why the pipeline failed, or nil if both
// exited cleanly.
func (p *pipeline) wait() error {
	p.once.Do(func() {
		ffExit := p.ff.Wait()
		if ffExit != nil {
			p.cancel() // don't wait for a quiet yt-dlp to notice the broken pipe
		}
		var ytExit error
		if p.yt != nil {
			ytExit = p.yt.Wait()
		}
		if p.fetched != nil {
			<-p.fetched
		}
		p.cancel()
		ffErr := p.ffErr.Bytes()
		var we *writeError
		switch {
		case p.parent.Err() != nil:
			p.err = fmt.Errorf("audio stream: %w", p.parent.Err())
		case p.fetchErr != nil && !errors.As(p.fetchErr, &we):
			p.err = p.fetchErr // a cut-off download, even if ffmpeg exited cleanly on its EOF
		case ytExit != nil && (lastError(p.ytErr.Bytes()) != "" || ffExit == nil):
			p.err = procError("yt-dlp", ytExit, p.ytErr.Bytes())
		case ffExit != nil:
			p.err = procError("ffmpeg", ffExit, ffErr)
		case ytExit != nil:
			p.err = procError("yt-dlp", ytExit, p.ytErr.Bytes())
		}
	})
	return p.err
}

func procError(name string, exit error, stderr []byte) error {
	if msg := lastError(stderr); msg != "" {
		return fmt.Errorf("%s: %s: %w", name, msg, exit)
	}
	return fmt.Errorf("%s: %w", name, exit)
}

// oggSource is a player.OpusSource over an Ogg Opus stream.
type oggSource struct {
	r      *oggreader.OggReader
	finish func() error // waits for the producer; non-nil if it failed
	stop   func()       // kills the producer
	closed atomic.Bool
}

// newOggSource reads the Ogg Opus header from r.
func newOggSource(r io.Reader, finish func() error, stop func()) (*oggSource, error) {
	or, _, err := oggreader.NewWith(r)
	if err != nil {
		return nil, fmt.Errorf("read ogg header: %w", err)
	}
	return &oggSource{r: or, finish: finish, stop: stop}, nil
}

// NextPacket returns the next 20 ms Opus packet, io.EOF at the end of a cleanly finished track,
// or the pipeline's error if a process failed (e.g. an expired source URL).
func (s *oggSource) NextPacket() ([]byte, error) {
	for {
		payload, _, err := s.r.ParseNextPage()
		if err != nil {
			if s.closed.Load() {
				return nil, errClosed
			}
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				// A corrupt page while ffmpeg may still be writing: waiting would block forever.
				s.stop()
				s.finish()
				return nil, fmt.Errorf("read ogg page: %w", err)
			}
			if ferr := s.finish(); ferr != nil {
				return nil, ferr
			}
			return nil, io.EOF
		}
		if bytes.HasPrefix(payload, []byte("OpusTags")) {
			continue
		}
		return payload, nil
	}
}

// Close kills the processes and waits for them. It is safe to call more than once.
func (s *oggSource) Close() error {
	s.closed.Store(true)
	s.stop()
	s.finish()
	return nil
}
