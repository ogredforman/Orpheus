package search

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// stubAudio answers every AudioSearch call with refs/err, or blocks until ctx ends when block is set.
type stubAudio struct {
	refs    []AudioRef
	err     error
	block   bool
	started chan struct{}
	calls   int
}

func (s *stubAudio) answer(ctx context.Context) ([]AudioRef, error) {
	s.calls++
	if s.block {
		close(s.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.refs, s.err
}

func (s *stubAudio) SearchSongs(ctx context.Context, _ string, _ int) ([]AudioRef, error) {
	return s.answer(ctx)
}
func (s *stubAudio) SearchVideos(ctx context.Context, _ string, _ int) ([]AudioRef, error) {
	return s.answer(ctx)
}
func (s *stubAudio) Resolve(ctx context.Context, _ string) (AudioRef, error) {
	refs, err := s.answer(ctx)
	if len(refs) == 0 {
		return AudioRef{}, err
	}
	return refs[0], err
}

func (s *stubAudio) StreamURL(ctx context.Context, _ AudioRef) (string, error) {
	refs, err := s.answer(ctx)
	if len(refs) == 0 {
		return "", err
	}
	return refs[0].URL, err
}

func TestFallbackAudio(t *testing.T) {
	native, ytdlp := []AudioRef{{URL: "native"}}, []AudioRef{{URL: "ytdlp"}}
	boom := errors.New("boom")
	tests := []struct {
		name              string
		primary, fallback stubAudio
		want              string // URL of the result; "" = error
		wantFallback      bool
	}{
		{"primary answers", stubAudio{refs: native}, stubAudio{refs: ytdlp}, "native", false},
		{"primary fails", stubAudio{err: boom}, stubAudio{refs: ytdlp}, "ytdlp", true},
		{"primary empty", stubAudio{}, stubAudio{refs: ytdlp}, "ytdlp", true},
		{"primary unsupported", stubAudio{err: ErrUnsupportedURL}, stubAudio{refs: ytdlp}, "ytdlp", true},
		{"both fail", stubAudio{err: boom}, stubAudio{err: io.EOF}, "", true},
	}
	for _, tt := range tests {
		for _, op := range []string{"songs", "videos", "resolve", "stream"} {
			t.Run(tt.name+"/"+op, func(t *testing.T) {
				p, fb := tt.primary, tt.fallback
				f := &FallbackAudio{Primary: &p, Fallback: &fb, Clock: clock.NewFake(time.Unix(0, 0)), Log: slog.New(slog.DiscardHandler)}
				var url string
				var err error
				switch op {
				case "songs", "videos":
					search := map[string]func(context.Context, string, int) ([]AudioRef, error){"songs": f.SearchSongs, "videos": f.SearchVideos}[op]
					var refs []AudioRef
					if refs, err = search(context.Background(), "q", 5); len(refs) > 0 {
						url = refs[0].URL
					}
				case "stream":
					url, err = f.StreamURL(context.Background(), AudioRef{URL: "https://example.com"})
				case "resolve":
					var ref AudioRef
					ref, err = f.Resolve(context.Background(), "https://example.com")
					url = ref.URL
					if tt.name == "primary empty" { // an empty AudioRef with no error is still an answer
						if url != "" || err != nil || fb.calls != 0 {
							t.Errorf("resolve: got %q, %v, fallback calls %d", url, err, fb.calls)
						}
						return
					}
				}
				if url != tt.want || (err == nil) != (tt.want != "") {
					t.Errorf("got %q, %v; want %q", url, err, tt.want)
				}
				if tt.want == "" && (!errors.Is(err, boom) || !errors.Is(err, io.EOF)) {
					t.Errorf("err = %v, want both errors", err)
				}
				if (fb.calls > 0) != tt.wantFallback {
					t.Errorf("fallback calls = %d, want called %v", fb.calls, tt.wantFallback)
				}
			})
		}
	}
}

func TestFallbackAudioLogLevel(t *testing.T) {
	for _, tt := range []struct {
		err      error
		wantWarn bool
	}{{ErrUnsupportedURL, false}, {errors.New("boom"), true}} {
		var buf bytes.Buffer
		f := &FallbackAudio{Primary: &stubAudio{err: tt.err}, Fallback: &stubAudio{refs: []AudioRef{{URL: "ytdlp"}}},
			Clock: clock.NewFake(time.Unix(0, 0)), Log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
		if _, err := f.Resolve(context.Background(), "https://soundcloud.com/a/b"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(buf.String(), "level=WARN"); got != tt.wantWarn {
			t.Errorf("%v: warned %v, want %v; log: %s", tt.err, got, tt.wantWarn, buf.String())
		}
	}
}

func TestFallbackAudioTimeout(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	p := &stubAudio{block: true, started: make(chan struct{})}
	f := &FallbackAudio{Primary: p, Fallback: &stubAudio{refs: []AudioRef{{URL: "ytdlp"}}}, Clock: clk, Log: slog.New(slog.DiscardHandler)}
	go func() {
		<-p.started
		clk.Advance(primaryTimeout)
	}()
	refs, err := f.SearchSongs(context.Background(), "q", 1)
	if err != nil || len(refs) != 1 || refs[0].URL != "ytdlp" {
		t.Errorf("got %v, %v; want the fallback's result", refs, err)
	}
}

func TestFallbackAudioCallerCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fb := &stubAudio{refs: []AudioRef{{URL: "ytdlp"}}}
	f := &FallbackAudio{Primary: &stubAudio{err: context.Canceled}, Fallback: fb, Clock: clock.NewFake(time.Unix(0, 0))}
	if _, err := f.SearchSongs(ctx, "q", 1); !errors.Is(err, context.Canceled) || fb.calls != 0 {
		t.Errorf("err = %v, fallback calls %d; want Canceled without a fallback", err, fb.calls)
	}
}
