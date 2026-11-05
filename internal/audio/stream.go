package audio

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4/pkg/media/oggreader"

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
// as 20 ms packets. Its input is the AudioRef's direct Stream URL when it has one, else yt-dlp's
// download of the URL (SPEC §7.4 step 2). Audio only passes through pipes and is never written to
// disk (SPEC §5 "Streams, not files"). Empty paths run the tool from PATH. It is safe for
// concurrent use.
type Streamer struct {
	YtDlp  string       // yt-dlp executable
	Deno   string       // Deno executable for YouTube's JS challenges
	FFmpeg string       // ffmpeg executable
	Log    *slog.Logger // nil = slog.Default()
}

var _ player.Streamer = (*Streamer)(nil)

// streamURLs matches URLs of any scheme (https, tcp, ...) in ffmpeg's errors on a direct stream: they hold the bot's IP.
var streamURLs = regexp.MustCompile(`\w+://\S+`)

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

// start runs ffmpeg on the direct URL, or when direct is "" on yt-dlp's download of link.
func (s *Streamer) start(ctx context.Context, link, direct string) (player.OpusSource, error) {
	pctx, cancel := context.WithCancel(ctx)
	p := &pipeline{parent: ctx, cancel: cancel, direct: direct != ""}
	p.ff = exec.CommandContext(pctx, cmp.Or(s.FFmpeg, "ffmpeg"), ffmpegArgs(direct)...)
	p.ff.Stderr, p.ff.WaitDelay = &p.ffErr, waitDelay

	var pr, pw *os.File
	if direct == "" {
		p.yt = exec.CommandContext(pctx, cmp.Or(s.YtDlp, "yt-dlp"), streamArgs(s.Deno, link)...)
		p.yt.Stderr, p.yt.WaitDelay = &p.ytErr, waitDelay
		// An os.Pipe the parent closes after start, so if ffmpeg dies yt-dlp gets a broken pipe.
		var err error
		if pr, pw, err = os.Pipe(); err != nil {
			cancel()
			return nil, err
		}
		p.yt.Stdout, p.ff.Stdin = pw, pr
	}
	closePipe := func() {
		if pr != nil {
			pr.Close()
			pw.Close()
		}
	}
	out, err := p.ff.StdoutPipe()
	if err != nil {
		cancel()
		closePipe()
		return nil, err
	}
	if err := p.ff.Start(); err != nil {
		cancel()
		closePipe()
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	if p.yt != nil {
		if err := p.yt.Start(); err != nil {
			closePipe()
			cancel()
			p.ff.Wait()
			return nil, fmt.Errorf("start yt-dlp: %w", err)
		}
	}
	closePipe()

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

// streamArgs are yt-dlp's arguments to write the best audio format of url to stdout.
func streamArgs(deno, url string) []string {
	args := []string{"--ignore-config", "--no-warnings", "-q", "--no-playlist", "-f", "bestaudio/best"}
	if deno != "" {
		args = append(args, "--js-runtimes", "deno:"+deno)
	}
	return append(args, "-o", "-", "--", url)
}

// ffmpegArgs read the direct URL, or any audio on stdin when it is "", and write 48 kHz stereo
// Opus in Ogg to stdout. -page_duration 20000 puts exactly one 20 ms packet in each Ogg page,
// since pion's oggreader returns whole page payloads.
func ffmpegArgs(direct string) []string {
	in := []string{"-i", "pipe:0"}
	if direct != "" {
		// Reconnect a dropped connection; a silent one fails after 5 s so Open can fall back.
		in = []string{"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5",
			"-rw_timeout", "5000000", "-i", direct}
	}
	args := append([]string{"-hide_banner", "-loglevel", "error"}, in...)
	return append(args, "-vn", "-af", loudnorm, "-c:a", "libopus", "-b:a", "128k", "-ar", "48000", "-ac", "2",
		"-frame_duration", "20", "-page_duration", "20000", "-f", "ogg", "pipe:1")
}

// pipeline is the running ffmpeg and, unless it reads a direct URL, the yt-dlp feeding it.
type pipeline struct {
	parent       context.Context
	cancel       context.CancelFunc
	yt, ff       *exec.Cmd // yt is nil for a direct URL
	ytErr, ffErr bytes.Buffer
	direct       bool // ffmpeg's errors name the direct URL, so they're redacted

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
		p.cancel()
		ffErr := p.ffErr.Bytes()
		if p.direct {
			ffErr = streamURLs.ReplaceAll(ffErr, []byte("<stream url>"))
		}
		switch {
		case p.parent.Err() != nil:
			p.err = fmt.Errorf("audio stream: %w", p.parent.Err())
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
