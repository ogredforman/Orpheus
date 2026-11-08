package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
)

// rangeServer serves data honoring Range (or ignoring it), cutting chosen responses short.
type rangeServer struct {
	data        []byte
	ignoreRange bool  // answer 200 with the whole body, like a server without Range support
	cut         []int // per request: bytes sent before the connection drops (missing or -1 = all)
	stall       bool  // a cut response hangs instead of dropping
	failAfter   int   // requests after this many drop before any byte (0 = never)

	mu     sync.Mutex
	ranges []string
}

func (s *rangeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	i := len(s.ranges)
	s.ranges = append(s.ranges, r.Header.Get("Range"))
	s.mu.Unlock()
	if s.failAfter > 0 && i >= s.failAfter {
		panic(http.ErrAbortHandler)
	}
	off := 0
	if !s.ignoreRange {
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &off)
	}
	body := s.data[off:]
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if !s.ignoreRange {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(s.data)-1, len(s.data)))
		w.WriteHeader(http.StatusPartialContent)
	}
	if i < len(s.cut) && s.cut[i] >= 0 {
		w.Write(body[:s.cut[i]])
		w.(http.Flusher).Flush()
		if s.stall {
			<-r.Context().Done()
			return
		}
		panic(http.ErrAbortHandler) // drop the connection mid-body
	}
	w.Write(body)
}

func (s *rangeServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ranges)
}

// packets reads src to its end.
func packets(t *testing.T, src interface{ NextPacket() ([]byte, error) }) [][]byte {
	t.Helper()
	var got [][]byte
	for {
		p, err := src.NextPacket()
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatalf("packet %d: %v", len(got), err)
		}
		got = append(got, p)
	}
}

func TestStreamerDirect(t *testing.T) {
	t.Setenv(stubEnv, "echo") // ffmpeg passes stdin through, so packets show the bytes fetched
	tone, err := os.ReadFile(toneFixture)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := newOggSource(bytes.NewReader(tone), func() error { return nil }, func() {})
	if err != nil {
		t.Fatal(err)
	}
	want := packets(t, fixture)
	half := strconv.Itoa(len(tone) / 2)
	ref := search.AudioRef{URL: "https://example.com/v"}
	// No yt-dlp, so a direct stream that fell back would fail.
	direct := &Streamer{YtDlp: "orpheus-no-such-ytdlp", FFmpeg: os.Args[0]}

	open := func(t *testing.T, s *Streamer, rs *rangeServer, path string) (*httptest.Server, interface {
		NextPacket() ([]byte, error)
	}) {
		t.Helper()
		rs.data = tone
		srv := httptest.NewServer(rs)
		t.Cleanup(srv.Close)
		r := ref
		r.Stream = srv.URL + path
		src, err := s.Open(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { src.Close() })
		return srv, src
	}

	for _, tc := range []struct {
		name   string
		srv    *rangeServer
		ranges []string
	}{
		{"whole body, still with a Range header", &rangeServer{}, []string{"bytes=0-"}},
		{"a drop mid-body resumes at the offset", &rangeServer{cut: []int{len(tone) / 2}},
			[]string{"bytes=0-", "bytes=" + half + "-"}},
		{"a server ignoring Range has the sent bytes skipped", &rangeServer{ignoreRange: true, cut: []int{len(tone) / 2}},
			[]string{"bytes=0-", "bytes=" + half + "-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, src := open(t, direct, tc.srv, "")
			if got := packets(t, src); !slices.EqualFunc(got, want, bytes.Equal) {
				t.Errorf("read %d packets, want the fixture's %d unchanged", len(got), len(want))
			}
			if got := tc.srv.seen(); !slices.Equal(got, tc.ranges) {
				t.Errorf("Range headers = %q, want %q", got, tc.ranges)
			}
		})
	}

	t.Run("a stall resumes on the Clock", func(t *testing.T) {
		clk := clock.NewFake(time.Unix(0, 0))
		rs := &rangeServer{cut: []int{len(tone) / 2}, stall: true}
		_, src := open(t, &Streamer{YtDlp: direct.YtDlp, FFmpeg: direct.FFmpeg, Clock: clk}, rs, "")
		stop := make(chan struct{})
		defer close(stop)
		go func() { // move time until the stall timer and the backoff fire
			for {
				select {
				case <-stop:
					return
				case <-time.After(10 * time.Millisecond):
					clk.Advance(time.Second)
				}
			}
		}()
		if got := packets(t, src); !slices.EqualFunc(got, want, bytes.Equal) {
			t.Errorf("read %d packets, want the fixture's %d", len(got), len(want))
		}
		if got := rs.seen(); !slices.Equal(got, []string{"bytes=0-", "bytes=" + half + "-"}) {
			t.Errorf("Range headers = %q, want a resume at %s", got, half)
		}
	})

	t.Run("a connection that keeps failing errors without the URL", func(t *testing.T) {
		rs := &rangeServer{cut: []int{len(tone) / 2}, failAfter: 1}
		srv, src := open(t, direct, rs, "/videoplayback?ip=203.0.113.7")
		var err error
		for err == nil {
			_, err = src.NextPacket()
		}
		if !strings.Contains(err.Error(), "fetch audio stream") || strings.Contains(err.Error(), "203.0.113.7") || strings.Contains(err.Error(), srv.URL) {
			t.Errorf("err = %v, want a fetch error without the URL", err)
		}
		// The first request, its resume, then fetchRetries more with nothing received.
		if got := len(rs.seen()); got != 2+fetchRetries {
			t.Errorf("made %d requests, want %d", got, 2+fetchRetries)
		}
	})

	t.Run("a refused direct stream falls back to yt-dlp", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "no", http.StatusForbidden)
		}))
		t.Cleanup(srv.Close)
		s := &Streamer{YtDlp: os.Args[0], FFmpeg: os.Args[0]}
		r := ref
		r.Stream = srv.URL
		src, err := s.Open(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { src.Close() })
		if got := packets(t, src); !slices.EqualFunc(got, want, bytes.Equal) {
			t.Errorf("read %d packets from yt-dlp, want the fixture's %d", len(got), len(want))
		}
	})

	t.Run("a cancelled open does not fall back", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := ref
		r.Stream = "http://127.0.0.1:1/v"
		if _, err := direct.Open(ctx, r); !errors.Is(err, context.Canceled) {
			t.Errorf("Open err = %v, want context.Canceled", err)
		}
	})
}

// pausedWriter stands in for an undrained ffmpeg: its first Write lasts well past fetchStall.
type pausedWriter struct {
	clk    *clock.Fake
	buf    bytes.Buffer
	paused bool
}

func (w *pausedWriter) Write(p []byte) (int, error) {
	if !w.paused {
		w.paused = true
		w.clk.Advance(3 * fetchStall)
	}
	return w.buf.Write(p)
}

func TestFetchSlowWriterIsNotAStall(t *testing.T) {
	tone, err := os.ReadFile(toneFixture)
	if err != nil {
		t.Fatal(err)
	}
	rs := &rangeServer{data: tone}
	srv := httptest.NewServer(rs)
	t.Cleanup(srv.Close)
	w := &pausedWriter{clk: clock.NewFake(time.Unix(0, 0))}
	if err := fetch(context.Background(), http.DefaultClient, w.clk, srv.URL, w); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(w.buf.Bytes(), tone) || len(rs.seen()) != 1 {
		t.Errorf("got %d bytes in %d requests, want the body in one", w.buf.Len(), len(rs.seen()))
	}
}

func TestRangeTotal(t *testing.T) {
	for h, want := range map[string]int64{"bytes 0-99/100": 100, "bytes 5-9/*": -1, "": -1, "bytes 0-1/x": -1} {
		if got := rangeTotal(h); got != want {
			t.Errorf("rangeTotal(%q) = %d, want %d", h, got, want)
		}
	}
}
