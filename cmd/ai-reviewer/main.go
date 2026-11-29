// Command ai-reviewer is the GitHub Action entry point.
//
// Stage 1: it only resolves and validates the configuration. The full pipeline
// (event → adapters → review.Run) is wired in stage 6.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

// Exit codes (see docs/CONTRACTS.md).
const (
	exitOK          = 0
	exitConfigError = 1
)

func main() {
	os.Exit(run())
}

func run() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Every error from Resolve is a configuration error (wrapped in config.ErrInvalid):
	// this is the only case where the Action exits non-zero (fail-open otherwise).
	cfg, err := config.Resolve(os.Getenv)
	if err != nil {
		logger.ErrorContext(ctx, "configuration error", "error", err)
		return exitConfigError
	}

	logger.InfoContext(ctx, "configuration loaded",
		"provider", cfg.Provider,
		"model", cfg.Model,
		"min_severity", cfg.MinSeverity.String(),
		"max_comments", cfg.MaxComments,
		"golangci", cfg.Linters.Golangci,
	)
	return exitOK
}
