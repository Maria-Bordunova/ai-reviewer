// Command ai-reviewer is the GitHub Action entry point.
//
// In GitHub Actions it reviews the pull request of the triggering event
// (GITHUB_EVENT_PATH, GITHUB_REPOSITORY, GITHUB_TOKEN, AI_REVIEW_API_KEY, INPUT_*).
// Locally it runs the LLM layer on an event file and a diff and prints JSON:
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

// version is set at build time (-ldflags "-X main.version=v1.2.3").
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	// Libraries that log through the default logger (Genkit) keep the JSON format.
	slog.SetDefault(logger)
	logger.Info("ai-reviewer", "version", version)

	fs := flag.NewFlagSet("ai-reviewer", flag.ContinueOnError)
	fs.SetOutput(stderr)
	eventPath := fs.String("event", "", "local run: path to a pull_request event JSON")
	diffPath := fs.String("diff", "", "local run: path to a unified diff (git diff base...head)")
	if err := fs.Parse(args); err != nil {
		return exitConfigError
	}

	// Graceful shutdown: on SIGINT/SIGTERM (job canceled, cancel-in-progress)
	// in-flight calls are canceled and the run ends with exit code 0.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *eventPath == "" && *diffPath == "" {
		if err := runAction(ctx, logger, getenv); err != nil {
			// Every error returned here is a configuration error (fail-open otherwise).
			logger.ErrorContext(ctx, "configuration error", "error", err)
			return exitConfigError
		}
		return exitOK
	}

	if *eventPath == "" || *diffPath == "" {
		logger.ErrorContext(ctx, "local run needs both -event and -diff")
		return exitConfigError
	}
	// Locally the config file is read from the working tree (the operator's own checkout).
	cfg, err := config.Resolve(getenv)
	if err != nil {
		logger.ErrorContext(ctx, "configuration error", "error", err)
		return exitConfigError
	}
	logConfig(ctx, logger, cfg)
	if err := runLocal(ctx, cfg, logger, getenv, *eventPath, *diffPath, stdout); err != nil {
		logger.ErrorContext(ctx, "local run failed", "error", err)
		if errors.Is(err, context.Canceled) {
			return exitOK
		}
		return exitLocalError
	}
	return exitOK
}

func logConfig(ctx context.Context, log *slog.Logger, cfg config.Config) {
	log.InfoContext(ctx, "configuration loaded",
		"provider", cfg.Provider,
		"model", cfg.Model,
		"min_severity", cfg.MinSeverity.String(),
		"max_comments", cfg.MaxComments,
		"golangci", cfg.Linters.Golangci,
	)
}
