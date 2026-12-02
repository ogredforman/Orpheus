package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/term"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/bot"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/config"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
	"github.com/ogredforman/Orpheus/internal/setup"
	"github.com/ogredforman/Orpheus/internal/store"
	"github.com/ogredforman/Orpheus/internal/youtube"
)

// version is set at release build time with -ldflags "-X main.version=<v>".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("orpheus", version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer func() { stop() }() // stop is replaced after the setup wizard

	if len(os.Args) > 1 && os.Args[1] == "search" {
		if err := runSearch(ctx, os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			stop()
			os.Exit(1)
		}
		return
	}

	cfg, err := config.Load("orpheus.env")
	if err != nil {
		slog.Error("Could not load settings.", "error", err)
		stop()
		os.Exit(1)
	}
	if cfg.Token == "" {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprintln(os.Stderr, noTokenMessage)
			stop()
			os.Exit(1)
		}
		stop() // while the wizard waits on stdin, Ctrl+C must quit right away
		w := &setup.Wizard{
			In:         bufio.NewReader(os.Stdin),
			Out:        os.Stdout,
			Validator:  setup.DiscordValidator{},
			ReadSecret: readSecret,
			OpenURL:    setup.OpenBrowser,
			EnvPath:    "orpheus.env",
		}
		token, key, err := w.Run(context.Background())
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		cfg.Token = config.Secret(token)
		if key != "" {
			cfg.LastFMKey = config.Secret(key)
		}
		ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	}
	// Logs also go to a file in the data dir, so an exe user still has them after the console
	// closes (ADR 0003). If it can't be opened, stdout alone still works.
	var out io.Writer = os.Stdout
	var logErr error
	if logErr = os.MkdirAll(cfg.DataDir, 0o700); logErr == nil {
		var f *cappedFile
		if f, logErr = openLog(cfg.DataDir); logErr == nil {
			defer f.Close()
			out = io.MultiWriter(os.Stdout, f)
		}
	}
	logger := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: cfg.LogLevel, ReplaceAttr: config.Redact(cfg.Token)}))
	if logErr != nil {
		logger.Warn("Logging to the console only; the log file couldn't be opened.", "err", logErr)
	}

	// A signal during startup cancels ctx mid-step; that's a normal exit, not a failure.
	if err := run(ctx, cfg, logger); err != nil && ctx.Err() == nil {
		logger.Error("Orpheus stopped because of an error.", "error", err)
		stop()
		os.Exit(1)
	}
}

// run prepares the tools and the database, then serves Discord until ctx is cancelled (SPEC §7.5).
func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	logger.Info("Starting Orpheus.", "version", version)
	inst := &setup.Installer{Dir: cfg.ToolsDir, Log: logger}
	tools, err := inst.Ensure(ctx)
	if err != nil {
		return fmt.Errorf("tools: %w", err)
	}
	go inst.UpdateLoop(ctx)

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	db, err := store.Open(ctx, filepath.Join(cfg.DataDir, "orpheus.db"))
	if err != nil {
		return err
	}
	defer db.Close() // after Run: workers have stopped (or the 10 s deadline passed and Store calls just fail)

	clk := clock.Real()
	route := &audio.Route{Clock: clk, Log: logger}
	route.Check(ctx) // before connecting, so the first /play already uses the right route
	go route.Loop(ctx)
	return bot.Run(ctx, cfg.Token.Reveal(), bot.Deps{
		Streamer: &audio.Streamer{YtDlp: tools.YtDlp, Deno: tools.Deno, FFmpeg: tools.FFmpeg, Log: logger, Clock: clk, Route: route},
		Store:    db,
		Rules:    db,
		Searcher: &search.Searcher{
			Catalog:    &search.CachedCatalog{Catalog: &deezer.Client{}, Clock: clk},
			Popularity: &search.CachedPopularity{Popularity: &lastfm.Client{Key: cfg.LastFMKey.Reveal()}, Clock: clk},
			Audio:      &search.FallbackAudio{Primary: &youtube.Client{}, Fallback: &audio.YtDlp{Path: tools.YtDlp, Deno: tools.Deno, Route: route}, Clock: clk, Log: logger},
			Clock:      clk,
			Log:        logger,
		},
		Clock: clk,
		Log:   logger,
	})
}

// noTokenMessage explains what to do when no token is configured and there's no terminal for the wizard (SPEC §7.5 step 2).
const noTokenMessage = "Orpheus needs a Discord bot token. Put DISCORD_TOKEN=<your token> in orpheus.env next to the program, or with Docker pass -e DISCORD_TOKEN=<your token>. The setup guide at https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#setup shows how to get a token."

// readSecret reads a hidden line. Ctrl+C restores the terminal first, since ReadPassword's own
// cleanup is skipped when the process exits mid-read and the shell would be left without echo.
func readSecret() (string, error) {
	fd := int(os.Stdin.Fd())
	if old, err := term.GetState(fd); err == nil {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		done := make(chan struct{})
		defer func() { signal.Stop(sig); close(done) }()
		go func() {
			select {
			case <-sig:
				_ = term.Restore(fd, old)
				fmt.Println()
				os.Exit(130)
			case <-done:
			}
		}()
	}
	b, err := term.ReadPassword(fd)
	return string(b), err
}
