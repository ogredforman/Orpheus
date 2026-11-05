package audio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

// toneFixture is 1 s of 440 Hz sine, encoded by ffmpeg with ffmpegArgs' Opus/Ogg settings.
const toneFixture = "../../testdata/audio/tone.ogg"

func TestFFmpegArgs(t *testing.T) {
	direct := strings.Join(ffmpegArgs("https://x/v"), " ")
	if !strings.Contains(direct, "-reconnect 1") || !strings.Contains(direct, "-i https://x/v -vn") {
		t.Errorf("ffmpegArgs(direct) = %q, want reconnect options and the URL as input", direct)
	}
	got := strings.Join(ffmpegArgs(""), " ")
	for _, want := range []string{
		"-i pipe:0", "-af " + loudnorm, "-c:a libopus", "-ar 48000", "-ac 2",
		"-frame_duration 20", "-page_duration 20000", "-f ogg pipe:1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ffmpegArgs() = %q, missing %q", got, want)
		}
	}
	if !strings.Contains(loudnorm, "loudnorm=I=") {
		t.Errorf("loudnorm = %q, want an EBU R128 loudnorm filter", loudnorm)
	}
}

func TestStreamArgs(t *testing.T) {
	got := streamArgs("/bin/deno", "-https://x")
	if !slices.Equal(got[len(got)-4:], []string{"-o", "-", "--", "-https://x"}) {
		t.Errorf("streamArgs = %q, want stdout output and the URL after --", got)
	}
	if !slices.Contains(got, "deno:/bin/deno") {
		t.Errorf("streamArgs = %q, missing the Deno runtime", got)
	}
}

func TestOggSourceFixture(t *testing.T) {
	f, err := os.Open(toneFixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	src, err := newOggSource(f, func() error { return nil }, func() {})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		p, err := src.NextPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("packet %d: %v", n, err)
		}
		if len(p) == 0 || strings.HasPrefix(string(p), "Opus") {
			t.Fatalf("packet %d = %q, want Opus audio", n, p)
		}
		n++
	}
	// 1 s at 20 ms per packet; the encoder may add a packet of padding.
	if n < 50 || n > 52 {
		t.Errorf("read %d packets, want about 50", n)
	}
}

func TestOggSourceProducerFailure(t *testing.T) {
	f, err := os.Open(toneFixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	boom := errors.New("yt-dlp: expired")
	src, err := newOggSource(f, func() error { return boom }, func() {})
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = src.NextPacket()
	}
	if !errors.Is(err, boom) {
		t.Errorf("end of stream err = %v, want the producer's error", err)
	}
}

func TestOggSourceCorruptPage(t *testing.T) {
	data, err := os.ReadFile(toneFixture)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff // breaks a page checksum mid-stream
	stopped := make(chan struct{})
	finish := func() error { <-stopped; return nil } // a producer that only ends when killed
	src, err := newOggSource(bytes.NewReader(data), finish, func() { close(stopped) })
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = src.NextPacket()
	}
	if errors.Is(err, io.EOF) {
		t.Errorf("corrupt page err = %v, want a read error", err)
	}
}

func TestStreamerStub(t *testing.T) {
	s := &Streamer{YtDlp: os.Args[0], FFmpeg: os.Args[0]}
	ref := search.AudioRef{URL: "https://example.com/v"}

	// closeQuickly fails the test if Close doesn't kill and reap both processes promptly.
	closeQuickly := func(t *testing.T, src interface{ Close() error }) {
		t.Helper()
		done := make(chan struct{})
		go func() { src.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Close did not stop the processes")
		}
	}

	t.Run("Close kills a live stream", func(t *testing.T) {
		t.Setenv(stubEnv, "stream")
		src, err := s.Open(context.Background(), ref)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 10 {
			if _, err := src.NextPacket(); err != nil {
				t.Fatalf("packet %d: %v", i, err)
			}
		}
		closeQuickly(t, src)
		if _, err := src.NextPacket(); !errors.Is(err, errClosed) {
			t.Errorf("NextPacket after Close = %v, want errClosed", err)
		}
		src.Close() // a second Close is harmless
	})
	t.Run("cancel ends the stream", func(t *testing.T) {
		t.Setenv(stubEnv, "stream")
		ctx, cancel := context.WithCancel(context.Background())
		src, err := s.Open(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeQuickly(t, src) })
		cancel()
		for err == nil {
			_, err = src.NextPacket()
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("NextPacket after cancel = %v, want context.Canceled", err)
		}
	})
	t.Run("a failing source carries yt-dlp's ERROR line", func(t *testing.T) {
		t.Setenv(stubEnv, "streamfail")
		_, err := s.Open(context.Background(), ref)
		if err == nil || !strings.Contains(err.Error(), "Video unavailable") {
			t.Errorf("Open err = %v, want yt-dlp's ERROR line", err)
		}
	})
	t.Run("a direct stream runs no yt-dlp", func(t *testing.T) {
		t.Setenv(stubEnv, "stream")
		direct := &Streamer{YtDlp: "orpheus-no-such-ytdlp", FFmpeg: os.Args[0]}
		src, err := direct.Open(context.Background(), search.AudioRef{URL: ref.URL, Stream: "https://x.test/v"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeQuickly(t, src) })
		if _, err := src.NextPacket(); err != nil {
			t.Errorf("packet: %v", err)
		}
	})
	t.Run("a refused direct stream falls back to yt-dlp", func(t *testing.T) {
		t.Setenv(stubEnv, "directfail")
		src, err := s.Open(context.Background(), search.AudioRef{URL: ref.URL, Stream: leakyURL})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeQuickly(t, src) })
		if _, err := src.NextPacket(); err != nil {
			t.Errorf("packet: %v", err)
		}
	})
	t.Run("a cancelled open does not fall back", func(t *testing.T) {
		t.Setenv(stubEnv, "directfail")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		noYtDlp := &Streamer{YtDlp: "orpheus-no-such-ytdlp", FFmpeg: os.Args[0]}
		if _, err := noYtDlp.Open(ctx, search.AudioRef{URL: ref.URL, Stream: leakyURL}); !errors.Is(err, context.Canceled) {
			t.Errorf("Open err = %v, want context.Canceled", err)
		}
	})
	t.Run("a direct stream's errors hide its URL", func(t *testing.T) {
		t.Setenv(stubEnv, "directdrop")
		src, err := s.Open(context.Background(), search.AudioRef{URL: ref.URL, Stream: leakyURL})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeQuickly(t, src) })
		for err == nil {
			_, err = src.NextPacket()
		}
		if !strings.Contains(err.Error(), "Connection reset") || strings.Contains(err.Error(), "203.0.113.7") {
			t.Errorf("err = %v, want ffmpeg's error without the URL", err)
		}
	})
	t.Run("missing ffmpeg", func(t *testing.T) {
		missing := &Streamer{YtDlp: os.Args[0], FFmpeg: "orpheus-no-such-ffmpeg"}
		if _, err := missing.Open(context.Background(), ref); err == nil {
			t.Error("missing ffmpeg: want an error")
		}
	})
}
