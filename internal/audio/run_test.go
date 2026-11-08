package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// stubEnv makes the test binary act as a fake yt-dlp or ffmpeg when YtDlp.Path points at it.
const stubEnv = "ORPHEUS_YTDLP_STUB"

func TestMain(m *testing.M) {
	switch os.Getenv(stubEnv) {
	case "":
		os.Exit(m.Run())
	case "partial": // one result printed, another failed
		fmt.Println(`{"webpage_url":"https://x/1","title":"one","uploader":"u","duration":60}`)
		fmt.Fprintln(os.Stderr, "ERROR: [youtube] abc: Video unavailable")
		os.Exit(1)
	case "fail":
		fmt.Fprintln(os.Stderr, "WARNING: noise\nERROR: [generic] nope: Unsupported URL")
		os.Exit(1)
	case "empty":
		os.Exit(0)
	case "stream": // as ffmpeg (args end in pipe:1): the fixture, then a live stream that never ends
		if os.Args[len(os.Args)-1] == "pipe:1" {
			f, _ := os.ReadFile(toneFixture)
			os.Stdout.Write(f)
		}
		time.Sleep(time.Hour)
	case "echo": // as ffmpeg: stdin to stdout, a pass-through "encoder"; as yt-dlp: the fixture
		if os.Args[len(os.Args)-1] == "pipe:1" {
			io.Copy(os.Stdout, os.Stdin)
		} else {
			f, _ := os.ReadFile(toneFixture)
			os.Stdout.Write(f)
		}
		os.Exit(0)
	case "streamfail": // yt-dlp fails; ffmpeg, like the real one, fails once its input ends
		if os.Args[len(os.Args)-1] == "pipe:1" {
			io.Copy(io.Discard, os.Stdin)
		} else {
			fmt.Fprintln(os.Stderr, "ERROR: [youtube] abc: Video unavailable")
		}
		os.Exit(1)
	}
}

func TestRunStub(t *testing.T) {
	y := &YtDlp{Path: os.Args[0]}
	ctx := context.Background()

	t.Run("partial output is kept", func(t *testing.T) {
		t.Setenv(stubEnv, "partial")
		refs, err := y.SearchVideos(ctx, "q", 5)
		if err != nil || len(refs) != 1 || refs[0].Title != "one" {
			t.Errorf("SearchVideos = %+v, %v; want the one printed ref", refs, err)
		}
	})
	t.Run("failure carries the ERROR line", func(t *testing.T) {
		t.Setenv(stubEnv, "fail")
		_, err := y.Resolve(ctx, "https://example.com/nope")
		if err == nil || !strings.Contains(err.Error(), "ERROR: [generic] nope: Unsupported URL") {
			t.Errorf("Resolve err = %v", err)
		}
	})
	t.Run("no output resolves to ErrNotFound", func(t *testing.T) {
		t.Setenv(stubEnv, "empty")
		if _, err := y.Resolve(ctx, "https://example.com/x"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Resolve err = %v, want ErrNotFound", err)
		}
	})
	t.Run("cancelled context fails despite partial output", func(t *testing.T) {
		t.Setenv(stubEnv, "partial")
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := y.SearchSongs(cctx, "q", 5); !errors.Is(err, context.Canceled) {
			t.Errorf("SearchSongs err = %v, want context.Canceled", err)
		}
	})
	t.Run("missing binary", func(t *testing.T) {
		missing := &YtDlp{Path: "orpheus-no-such-yt-dlp"}
		if _, err := missing.SearchVideos(ctx, "q", 1); err == nil {
			t.Error("missing binary: want an error")
		}
	})
}
