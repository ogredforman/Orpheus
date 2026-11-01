// Command voicespike is a throwaway go/no-go check (PLAN 0.2): it joins one voice channel with
// disgo + dave-go (pure Go DAVE) and plays one URL through yt-dlp -> ffmpeg (Opus in Ogg) -> pion
// oggreader. Delete it once internal/bot has a real Voice adapter.
//
// Usage: DISCORD_TOKEN=... go run ./cmd/voicespike -guild <id> -channel <id> -url <url>
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"
	"github.com/pion/webrtc/v4/pkg/media/oggreader"
	"github.com/thomas-vilte/dave-go/session"
)

func main() {
	guild := flag.String("guild", "", "guild (server) ID")
	channel := flag.String("channel", "", "voice channel ID")
	url := flag.String("url", "", "URL to play")
	flag.Parse()
	if err := run(*guild, *channel, *url); err != nil {
		slog.Error("voicespike failed", slog.Any("err", err))
		os.Exit(1)
	}
}

func run(guildArg, channelArg, url string) error {
	token := os.Getenv("DISCORD_TOKEN")
	if token == "" || url == "" {
		return errors.New("set DISCORD_TOKEN and pass -guild, -channel and -url")
	}
	guildID, err := snowflake.Parse(guildArg)
	if err != nil {
		return fmt.Errorf("bad -guild: %w", err)
	}
	channelID, err := snowflake.Parse(channelArg)
	if err != nil {
		return fmt.Errorf("bad -channel: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client, err := disgo.New(token,
		bot.WithGatewayConfigOpts(gateway.WithIntents(gateway.IntentGuilds, gateway.IntentGuildVoiceStates)),
		bot.WithVoiceManagerConfigOpts(voice.WithDaveSessionCreateFunc(session.CreateFunc(
			session.WithSessionHook(func(s *session.Session) {
				slog.Info("dave session created", slog.Any("state", s.State()))
			}),
		))),
	)
	if err != nil {
		return fmt.Errorf("create client: %w", err) // disgo errors don't include the token
	}
	defer client.Close(context.Background())
	if err := client.OpenGateway(ctx); err != nil {
		return fmt.Errorf("open gateway: %w", err)
	}

	conn := client.VoiceManager.CreateConn(guildID)
	openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := conn.Open(openCtx, channelID, false, true); err != nil {
		return fmt.Errorf("join voice channel: %w", err)
	}
	defer conn.Close(context.Background())
	slog.Info("joined voice channel")

	// Streamed through pipes only: nothing touches disk (SPEC §5 "Streams, not files").
	ytdlp := exec.CommandContext(ctx, "yt-dlp", "-q", "-f", "bestaudio", "-o", "-", url)
	ytdlp.Stderr = os.Stderr
	ffmpeg := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-i", "pipe:0",
		"-vn", "-c:a", "libopus", "-b:a", "128k", "-ar", "48000", "-ac", "2",
		"-frame_duration", "20", "-page_duration", "20000", "-f", "ogg", "pipe:1")
	ffmpeg.Stderr = os.Stderr
	if ffmpeg.Stdin, err = ytdlp.StdoutPipe(); err != nil {
		return err
	}
	out, err := ffmpeg.StdoutPipe()
	if err != nil {
		return err
	}
	if err := ytdlp.Start(); err != nil {
		return fmt.Errorf("start yt-dlp: %w", err)
	}
	if err := ffmpeg.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	ogg, _, err := oggreader.NewWith(out)
	if err != nil {
		return fmt.Errorf("read ogg header: %w", err)
	}
	done := make(chan struct{})
	conn.SetOpusFrameProvider(&oggProvider{r: ogg, done: done})
	select {
	case <-done:
		slog.Info("playback finished")
	case <-ctx.Done():
		slog.Info("interrupted")
	}
	_ = ffmpeg.Wait()
	_ = ytdlp.Wait()
	return nil
}

// oggProvider hands disgo one Opus packet per call; disgo's sender paces calls at 20 ms.
// ffmpeg's -page_duration 20000 puts exactly one 20 ms packet in each Ogg page, since pion's
// oggreader returns whole page payloads.
type oggProvider struct {
	r    *oggreader.OggReader
	done chan struct{}
}

func (p *oggProvider) ProvideOpusFrame() ([]byte, error) {
	for {
		payload, _, err := p.r.ParseNextPage()
		if err != nil {
			p.Close()
			return nil, io.EOF
		}
		if bytes.HasPrefix(payload, []byte("OpusTags")) {
			continue
		}
		return payload, nil
	}
}

func (p *oggProvider) Close() {
	select {
	case <-p.done:
	default:
		close(p.done)
	}
}
