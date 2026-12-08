package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
	"github.com/Maria-Bordunova/ai-reviewer/internal/lint/golangci"
	"github.com/Maria-Bordunova/ai-reviewer/internal/llm/genkit"
	"github.com/Maria-Bordunova/ai-reviewer/internal/llm/prompt"
	"github.com/Maria-Bordunova/ai-reviewer/internal/report"
	"github.com/Maria-Bordunova/ai-reviewer/internal/review"
	"github.com/Maria-Bordunova/ai-reviewer/internal/vcs/github"
)

// errConfig marks problems with the Action setup (environment, event, config):
// the only failures that end the job with a non-zero exit code.
var errConfig = errors.New("configuration error")

// actionEnv is what the GitHub Actions runner provides.
type actionEnv struct {
	token       string // never logged
	apiKey      string // never logged
	owner, repo string
	eventPath   string
	apiURL      string
	workspace   string
	stepSummary string
}

// firstEnv returns the first non-empty variable. Secrets may come as plain
// variables (env: in the workflow) or as Docker action inputs (INPUT_*; GitHub
// keeps the hyphen, the underscore form is accepted for local runs).
func firstEnv(getenv func(string) string, names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

func readActionEnv(getenv func(string) string) (actionEnv, error) {
	e := actionEnv{
		token:       firstEnv(getenv, "GITHUB_TOKEN", "INPUT_GITHUB-TOKEN", "INPUT_GITHUB_TOKEN"),
		apiKey:      firstEnv(getenv, genkit.APIKeyEnv, "INPUT_API-KEY", "INPUT_API_KEY"),
		eventPath:   getenv("GITHUB_EVENT_PATH"),
		apiURL:      getenv("GITHUB_API_URL"),
		workspace:   cmp.Or(getenv("GITHUB_WORKSPACE"), "."),
		stepSummary: getenv("GITHUB_STEP_SUMMARY"),
	}
	var errs []error
	if e.token == "" {
		errs = append(errs, errors.New("GITHUB_TOKEN (or the github-token input) is not set"))
	}
	if e.eventPath == "" {
		errs = append(errs, errors.New("GITHUB_EVENT_PATH is not set (not running in GitHub Actions? use -event and -diff for a local run)"))
	}
	repo := getenv("GITHUB_REPOSITORY")
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		errs = append(errs, fmt.Errorf("GITHUB_REPOSITORY %q is not owner/repo", repo))
	}
	e.owner, e.repo = owner, name
	if len(errs) > 0 {
		return e, fmt.Errorf("%w: %w", errConfig, errors.Join(errs...))
	}
	return e, nil
}

// runAction reviews the pull request of the triggering event. It returns an
// error only for configuration problems; everything else is fail-open.
func runAction(ctx context.Context, log *slog.Logger, getenv func(string) string) error {
	env, err := readActionEnv(getenv)
	if err != nil {
		return err
	}
	ev, err := readEvent(env.eventPath)
	if err != nil {
		return fmt.Errorf("%w: %w", errConfig, err)
	}
	if ev.PullRequest.Number <= 0 || ev.PullRequest.Base.SHA == "" {
		return fmt.Errorf("%w: the event has no pull_request: trigger the workflow with pull_request events", errConfig)
	}

	vcs, err := github.New(github.Options{
		Token: env.token, BaseURL: env.apiURL, BotLogin: github.DefaultBotLogin, Logger: log,
	})
	if err != nil {
		return fmt.Errorf("%w: %w", errConfig, err)
	}

	cfg, warnings, err := loadConfig(ctx, log, vcs, env, ev.PullRequest.Base.SHA, getenv)
	if err != nil {
		return err
	}
	logConfig(ctx, log, cfg)

	ok, why := ev.assigned(cfg.Reviewers)
	if !ok {
		res := review.Result{Owner: env.owner, Repo: env.repo, Number: ev.PullRequest.Number,
			Skipped: fmt.Sprintf("the pull request is not assigned to the AI reviewer (no %q label, no review requested from the reviewers input)", TriggerLabel)}
		log.InfoContext(ctx, "review skipped", "reason", res.Skipped, "action", ev.Action)
		writeStepSummary(ctx, log, env, res)
		return nil
	}
	log.InfoContext(ctx, "pull request assigned", "trigger", why, "action", ev.Action)

	deps := review.Deps{VCS: vcs}
	if cfg.Linters.Golangci {
		deps.Linter = golangci.New(golangci.Options{WorkDir: env.workspace, Logger: log})
	}
	client, err := genkit.New(ctx, genkit.Options{
		Provider: cfg.Provider, Model: cfg.Model, BaseURL: cfg.BaseURL,
		APIKey: env.apiKey, Timeout: cfg.RequestTimeout, Logger: log,
	})
	if err != nil {
		// Fail-open: e.g. a PR from Dependabot has no secrets; the linter still runs.
		w := fmt.Sprintf("LLM review disabled: %v", err)
		log.WarnContext(ctx, w)
		warnings = append(warnings, w)
	} else {
		deps.LLM = genkit.NewReviewer(client, genkit.ReviewerOptions{
			MaxBatchChars: cfg.MaxBatchChars, Concurrency: cfg.LLMConcurrency,
			MaxFindings: cfg.MaxComments, Logger: log,
		})
	}

	res := review.Run(ctx, deps, review.Options{
		Owner: env.owner, Repo: env.repo, Number: ev.PullRequest.Number, HeadSHA: ev.PullRequest.Head.SHA,
		Files: report.FileLimits{
			Exclude: cfg.ExcludePatterns(), MaxFiles: cfg.MaxFiles, MaxPatchBytes: cfg.MaxPatchBytes,
		},
		MinSeverity: cfg.MinSeverity, MaxComments: cfg.MaxComments,
		Rules: cfg.Rules, Language: cfg.Language,
		Provider: cfg.Provider, Model: cfg.Model, PromptVersion: prompt.PromptVersion,
		Warnings: warnings, Logger: log,
	})
	log.InfoContext(ctx, "review finished",
		"skipped", res.Skipped, "incremental", res.Incremental,
		"files_reviewed", len(res.Files.Files), "files_skipped", len(res.Files.Skipped),
		"inline", len(res.Findings.Inline), "outside_diff", len(res.Findings.OutsideDiff),
		"review_posted", res.ReviewPosted, "summary_posted", res.SummaryPosted,
		"input_tokens", res.InputTokens, "output_tokens", res.OutputTokens, "warnings", len(res.Warnings))

	writeStepSummary(ctx, log, env, res)
	return nil
}

func writeStepSummary(ctx context.Context, log *slog.Logger, env actionEnv, res review.Result) {
	if env.stepSummary == "" {
		return
	}
	if err := appendFile(env.stepSummary, res.Markdown()); err != nil {
		log.WarnContext(ctx, "cannot write the step summary", "error", err)
	}
}

// loadConfig reads the config file from the PR base commit, so the pull request
// under review cannot change its own rules, limits or provider. A missing file
// means defaults; an unreadable one (API failure) means defaults plus a warning;
// an invalid one is a configuration error.
func loadConfig(ctx context.Context, log *slog.Logger, vcs *github.Client, env actionEnv, baseSHA string,
	getenv func(string) string,
) (config.Config, []string, error) {
	path := strings.TrimPrefix(config.PathFromInputs(getenv), "./")
	source := fmt.Sprintf("%s at base %.7s", path, baseSHA)
	var warnings []string
	data, err := vcs.GetFile(ctx, env.owner, env.repo, path, baseSHA)
	switch {
	case errors.Is(err, github.ErrNotFound):
		log.InfoContext(ctx, "no config file at the base commit, using defaults", "path", path)
		data = nil
	case err != nil:
		w := fmt.Sprintf("config %s could not be read, defaults and inputs are used: %v", source, err)
		log.WarnContext(ctx, w)
		warnings = append(warnings, w)
		data = nil
	}
	cfg, err := config.ResolveData(data, source, getenv)
	if err != nil {
		return cfg, nil, err
	}
	return cfg, warnings, nil
}

func appendFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: GITHUB_STEP_SUMMARY set by the runner
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
