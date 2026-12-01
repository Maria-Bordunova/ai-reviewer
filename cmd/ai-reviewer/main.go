// Command ai-reviewer is the GitHub Action entry point.
//
// Until stage 6 wires the full pipeline (event → adapters → review.Run), it
// resolves and validates the configuration and supports a local LLM smoke run:
//
//	ai-reviewer -event event.json -diff pr.diff
package main

import (
	"context"
	"errors"
	"flag"
	"io"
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
	exitLocalError  = 2 // local smoke run only; the Action itself is fail-open
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	// Libraries that log through the default logger (Genkit) keep the JSON format.
	slog.SetDefault(logger)

	fs := flag.NewFlagSet("ai-reviewer", flag.ContinueOnError)
	fs.SetOutput(stderr)
	eventPath := fs.String("event", "", "local run: path to a pull_request event JSON")
	diffPath := fs.String("diff", "", "local run: path to a unified diff (git diff base...head)")
	if err := fs.Parse(args); err != nil {
		return exitConfigError
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Every error from Resolve is a configuration error (wrapped in config.ErrInvalid):
	// this is the only case where the Action exits non-zero (fail-open otherwise).
	cfg, err := config.Resolve(getenv)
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

	if *eventPath != "" || *diffPath != "" {
		if *eventPath == "" || *diffPath == "" {
			logger.ErrorContext(ctx, "local run needs both -event and -diff")
			return exitConfigError
		}
		if err := runLocal(ctx, cfg, logger, getenv, *eventPath, *diffPath, stdout); err != nil {
			logger.ErrorContext(ctx, "local run failed", "error", err)
			if errors.Is(err, context.Canceled) {
				return exitOK
			}
			return exitLocalError
		}
	}
	return exitOK
}
