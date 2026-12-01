package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/llm/genkit"
	"github.com/Maria-Bordunova/ai-reviewer/internal/llm/prompt"
	"github.com/Maria-Bordunova/ai-reviewer/internal/report"
)

// localEvent is the subset of a pull_request event payload used by the local run.
type localEvent struct {
	PullRequest struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Base   struct {
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	} `json:"pull_request"`
}

type localFinding struct {
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Severity   string `json:"severity"`
	Category   string `json:"category"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

type localReport struct {
	Provider      string         `json:"provider"`
	Model         string         `json:"model"`
	PromptVersion string         `json:"prompt_version"`
	Reviewed      []string       `json:"files_reviewed"`
	Skipped       []string       `json:"files_skipped,omitempty"`
	Summary       string         `json:"summary"`
	Findings      []localFinding `json:"findings"`
	InputTokens   int            `json:"input_tokens"`
	OutputTokens  int            `json:"output_tokens"`
	Warnings      []string       `json:"warnings,omitempty"`
}

// runLocal reviews a local diff with the configured LLM and prints the result as
// JSON. Nothing is sent to GitHub and the linter is not run: it is the manual smoke
// test for the LLM layer (see README, "Local smoke test").
func runLocal(ctx context.Context, cfg config.Config, log *slog.Logger, getenv func(string) string,
	eventPath, diffPath string, stdout io.Writer,
) error {
	pr, err := readLocalPR(eventPath, diffPath)
	if err != nil {
		return err
	}
	sel := report.SelectFiles(pr.Files, report.FileLimits{
		Exclude: cfg.ExcludePatterns(), MaxFiles: cfg.MaxFiles, MaxPatchBytes: cfg.MaxPatchBytes,
	})
	rep := localReport{Provider: cfg.Provider, Model: cfg.Model, PromptVersion: prompt.PromptVersion, Findings: []localFinding{}}
	files := make([]domain.ChangedFile, 0, len(sel.Files))
	for _, f := range sel.Files {
		files = append(files, f.ChangedFile)
		rep.Reviewed = append(rep.Reviewed, f.Path)
	}
	for _, s := range sel.Skipped {
		rep.Skipped = append(rep.Skipped, fmt.Sprintf("%s (%s)", s.Path, s.Reason))
	}

	client, err := genkit.New(ctx, genkit.Options{
		Provider: cfg.Provider, Model: cfg.Model, BaseURL: cfg.BaseURL,
		APIKey: getenv(genkit.APIKeyEnv), Timeout: cfg.RequestTimeout, Logger: log,
	})
	if err != nil {
		return err
	}
	reviewer := genkit.NewReviewer(client, genkit.ReviewerOptions{
		MaxBatchChars: cfg.MaxBatchChars, Concurrency: cfg.LLMConcurrency,
		MaxFindings: cfg.MaxComments, Logger: log,
	})
	out, err := reviewer.Review(ctx, domain.LLMInput{
		PR: pr, Files: files, Rules: cfg.Rules, Language: cfg.Language,
	})
	rep.Summary, rep.Warnings = out.Summary, out.Warnings
	rep.InputTokens, rep.OutputTokens = out.InputTokens, out.OutputTokens
	for _, f := range out.Findings {
		rep.Findings = append(rep.Findings, localFinding{
			Path: f.Path, Line: f.Line, Severity: f.Severity.String(), Category: f.Category,
			Message: f.Message, Suggestion: f.Suggestion,
		})
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if encErr := enc.Encode(rep); encErr != nil {
		return encErr
	}
	return err
}

func readLocalPR(eventPath, diffPath string) (domain.PullRequest, error) {
	var pr domain.PullRequest
	raw, err := os.ReadFile(eventPath) //nolint:gosec // G304: path given by the operator on the command line
	if err != nil {
		return pr, fmt.Errorf("read event: %w", err)
	}
	var ev localEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return pr, fmt.Errorf("parse event %s: %w", eventPath, err)
	}
	pr.Number, pr.Title, pr.Body = ev.PullRequest.Number, ev.PullRequest.Title, ev.PullRequest.Body
	pr.BaseSHA, pr.HeadSHA = ev.PullRequest.Base.SHA, ev.PullRequest.Head.SHA

	text, err := os.ReadFile(diffPath) //nolint:gosec // G304: path given by the operator on the command line
	if err != nil {
		return pr, fmt.Errorf("read diff: %w", err)
	}
	patches, err := diff.SplitPatch(string(text))
	if err != nil {
		return pr, err
	}
	for _, p := range patches {
		status := domain.FileModified
		switch {
		case p.Deleted:
			status = domain.FileRemoved
		case p.Added:
			status = domain.FileAdded
		case p.PreviousPath != "":
			status = domain.FileRenamed
		}
		pr.Files = append(pr.Files, domain.ChangedFile{
			Path: p.Path, PreviousPath: p.PreviousPath, Status: status, Patch: p.Patch,
		})
	}
	return pr, nil
}
