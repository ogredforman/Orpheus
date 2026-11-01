package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ogredforman/Orpheus/internal/config"
)

func main() {
	cfg, err := config.Load("orpheus.env")
	if err != nil {
		slog.Error("Could not load settings.", "error", err)
		os.Exit(1)
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	err = run(logger)
	if err != nil {
		switch {
		case errors.Is(err, context.Canceled):
			logger.Info("Application Terminated. Reason: Shutdown signal received.")
			os.Exit(0)
		default:
			logger.Error("Application Terminated. Error:", "error", err)
			os.Exit(1)
		}
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("Initializing Orpheus...")

	// TODO: disgo init

	logger.Info("Bot running. Press Ctrl+C to exit.")

	select {
	case <-ctx.Done():
		logger.Info("Shutdown received. Terminating within 10s...")

		_, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		return ctx.Err()
	}

}
