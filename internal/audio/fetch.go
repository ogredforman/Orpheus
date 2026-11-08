package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

const (
	// fetchStall is how long a direct stream may send nothing before its request is dropped and resumed.
	fetchStall = 5 * time.Second
	// fetchRetries is how many requests in a row may fail without receiving a byte before the stream errors.
	fetchRetries = 3
	// fetchBackoff is the first wait before a retry; it doubles with each failure in a row.
	fetchBackoff = 250 * time.Millisecond
)

// errStalled replaces a request error caused by the stall timer.
var errStalled = errors.New("no data for too long")

// writeError is a failed write to ffmpeg: ffmpeg is gone, so retrying is pointless and ffmpeg's
// own error says why.
type writeError struct{ err error }

func (e *writeError) Error() string { return "write to ffmpeg: " + e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// permanentError is a refusal that a retry won't change (a 4xx status).
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// fetch copies the direct audio URL to w with Range requests. Every request sends a Range header,
// since YouTube throttles a plain GET to about real time. A dropped or stalled connection resumes
// at the byte offset reached. A server that ignores Range (200) has the bytes already written
// skipped. Errors never include the URL: it holds the bot's IP.
func fetch(ctx context.Context, client *http.Client, clk clock.Clock, link string, w io.Writer) error {
	var off int64
	total := int64(-1)
	failures := 0
	for {
		n, size, err := fetchFrom(ctx, client, clk, link, off, w)
		off += n
		if size >= 0 {
			total = size
		}
		if err == nil && (total < 0 || off >= total) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			err = io.ErrUnexpectedEOF // the body ended short of the total
		}
		var we *writeError
		var pe *permanentError
		if errors.As(err, &we) || errors.As(err, &pe) {
			return fmt.Errorf("fetch audio stream: %w", err)
		}
		if n > 0 {
			failures = 0
		} else if failures++; failures > fetchRetries {
			return fmt.Errorf("fetch audio stream: %w", err)
		}
		if err := sleep(ctx, clk, fetchBackoff<<max(failures-1, 0)); err != nil {
			return err
		}
	}
}

// fetchFrom makes one request from byte off and copies what arrives to w. It returns the bytes
// written past off and the full size when the response gives it (-1 if not).
func fetchFrom(ctx context.Context, client *http.Client, clk clock.Clock, link string, off int64, w io.Writer) (n, total int64, err error) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, link, nil)
	if err != nil {
		return 0, -1, &permanentError{errors.New("invalid stream URL")}
	}
	req.Header.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-")

	var stalled atomic.Bool
	arm := func() clock.Timer { return clk.AfterFunc(fetchStall, func() { stalled.Store(true); cancel() }) }
	timer := arm()
	defer func() { timer.Stop() }()

	resp, err := client.Do(req)
	if err != nil {
		return 0, -1, redact(err, &stalled)
	}
	defer resp.Body.Close()
	skip := int64(0)
	switch resp.StatusCode {
	case http.StatusPartialContent:
		total = rangeTotal(resp.Header.Get("Content-Range"))
	case http.StatusOK: // Range ignored: the body starts at byte 0
		total, skip = resp.ContentLength, off
	default:
		err := fmt.Errorf("HTTP %d", resp.StatusCode)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return 0, -1, &permanentError{err}
		}
		return 0, -1, err
	}

	buf := make([]byte, 32<<10)
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			// Only the network is timed: Write blocks while ffmpeg isn't drained (e.g. paused).
			timer.Stop()
			chunk := buf[:k]
			if skip > 0 {
				d := min(skip, int64(len(chunk)))
				chunk, skip = chunk[d:], skip-d
			}
			if len(chunk) > 0 {
				if _, werr := w.Write(chunk); werr != nil {
					return n, total, &writeError{werr}
				}
				n += int64(len(chunk))
			}
			timer = arm()
		}
		if errors.Is(rerr, io.EOF) {
			if skip > 0 {
				return n, total, io.ErrUnexpectedEOF
			}
			return n, total, nil
		}
		if rerr != nil {
			return n, total, redact(rerr, &stalled)
		}
	}
}

// rangeTotal is the full size from a Content-Range header ("bytes 0-99/100"), or -1.
func rangeTotal(h string) int64 {
	_, size, ok := strings.Cut(h, "/")
	if !ok {
		return -1
	}
	v, err := strconv.ParseInt(size, 10, 64)
	if err != nil {
		return -1
	}
	return v
}

// redact drops the URL net/http puts in its errors, and names a stall as one.
func redact(err error, stalled *atomic.Bool) error {
	if stalled.Load() {
		return errStalled
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// sleep waits d on the Clock, or until ctx is done.
func sleep(ctx context.Context, clk clock.Clock, d time.Duration) error {
	done := make(chan struct{})
	t := clk.AfterFunc(d, func() { close(done) })
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
