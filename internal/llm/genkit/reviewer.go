package genkit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/llm/prompt"
	"github.com/Maria-Bordunova/ai-reviewer/internal/review"
)

// ReviewerOptions tunes batching and concurrency.
type ReviewerOptions struct {
	MaxBatchChars int // budget of rendered diff characters per call; default 60000
	Concurrency   int // parallel calls; default 3
	MaxFindings   int // per batch; default prompt.DefaultMaxFindings
	Logger        *slog.Logger
}

// Reviewer implements review.LLMReviewer on top of Client.
type Reviewer struct {
	c    *Client
	opts ReviewerOptions
}

var _ review.LLMReviewer = (*Reviewer)(nil)

// NewReviewer creates the LLM review layer.
func NewReviewer(c *Client, opts ReviewerOptions) *Reviewer {
	if opts.MaxBatchChars <= 0 {
		opts.MaxBatchChars = 60000
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 3
	}
	if opts.MaxFindings <= 0 {
		opts.MaxFindings = prompt.DefaultMaxFindings
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	return &Reviewer{c: c, opts: opts}
}

// Response is the JSON schema the model must answer with.
type Response struct {
	Summary  string            `json:"summary"`
	Findings []ResponseFinding `json:"findings"`
}

// ResponseFinding is one finding in Response.
type ResponseFinding struct {
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Severity   string `json:"severity" jsonschema:"enum=info,enum=warning,enum=error"`
	Category   string `json:"category" jsonschema:"enum=bug,enum=security,enum=performance,enum=style,enum=tests,enum=maintainability"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// maxAttempts: one retry after an invalid answer (ADR-0001 §4.3 p.5).
const maxAttempts = 2

// Review splits the files into batches, reviews them in parallel and merges the
// validated results. A batch whose answer stays invalid after a retry is dropped
// with a warning; an error is returned only when every batch failed.
func (r *Reviewer) Review(ctx context.Context, in domain.LLMInput) (domain.LLMOutput, error) {
	var out domain.LLMOutput
	files := make([]prompt.File, 0, len(in.Files))
	for _, f := range in.Files {
		pf, err := prompt.RenderFile(f)
		if errors.Is(err, diff.ErrEmptyPatch) {
			continue // binary or too large for the GitHub API: nothing to show the model
		}
		if err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: diff not sent to the LLM: %v", f.Path, err))
			continue
		}
		files = append(files, pf)
	}
	batches := Batches(files, r.opts.MaxBatchChars)
	if len(batches) == 0 {
		return out, nil
	}

	results := make([]batchResult, len(batches))
	var g errgroup.Group
	g.SetLimit(r.opts.Concurrency)
	for i, b := range batches {
		g.Go(func() error {
			results[i] = r.reviewBatch(ctx, in, i+1, len(batches), b)
			return nil
		})
	}
	_ = g.Wait() // goroutines never return errors; failures are in results

	var (
		summaries []string
		failed    int
		firstErr  error
		usage     Usage
	)
	for _, res := range results {
		usage.add(res.usage)
		out.Warnings = append(out.Warnings, res.warnings...)
		if res.err != nil {
			failed++
			if firstErr == nil {
				firstErr = res.err
			}
			continue
		}
		if s := strings.TrimSpace(res.summary); s != "" {
			summaries = append(summaries, s)
		}
		out.Findings = append(out.Findings, res.findings...)
	}
	out.Summary = strings.Join(summaries, "\n\n")
	out.InputTokens, out.OutputTokens = usage.InputTokens, usage.OutputTokens
	if failed == len(batches) {
		return out, fmt.Errorf("llm: all %d batch(es) failed: %w", failed, firstErr)
	}
	return out, nil
}

type batchResult struct {
	summary  string
	findings []domain.Finding
	usage    Usage
	warnings []string
	err      error
}

func (r *Reviewer) reviewBatch(ctx context.Context, in domain.LLMInput, n, total int, files []prompt.File) batchResult {
	var res batchResult
	paths := make(map[string]bool, len(files))
	names := make([]string, 0, len(files))
	for _, f := range files {
		paths[f.Path] = true
		names = append(names, f.Path)
	}
	var linter []domain.Finding
	for _, f := range in.LinterFindings {
		if paths[f.Path] {
			linter = append(linter, f)
		}
	}
	p, err := prompt.Build(prompt.Input{
		Title: in.PR.Title, Body: in.PR.Body, Files: files,
		Rules: in.Rules, LinterFindings: linter, Language: in.Language,
		MaxFindings: r.opts.MaxFindings,
	})
	if err != nil {
		res.err = err
		return res
	}

	log := r.opts.Logger.With("batch", n, "batches", total, "files", len(files))
	start := time.Now()
	var resp *Response
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var u Usage
		resp, u, err = GenerateData[Response](ctx, r.c, p.System, p.User)
		res.usage.add(u)
		if err == nil {
			break
		}
		log.WarnContext(ctx, "llm batch: invalid or failed answer", "attempt", attempt, "error", err)
		if ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		res.err = err
		res.warnings = append(res.warnings, fmt.Sprintf("LLM batch %d/%d (%s) skipped: %v", n, total, strings.Join(names, ", "), err))
		return res
	}

	res.summary = resp.Summary
	var dropped int
	res.findings, dropped = validate(resp.Findings, paths, r.opts.MaxFindings)
	log.InfoContext(ctx, "llm batch done", "findings", len(res.findings), "dropped", dropped,
		"input_tokens", res.usage.InputTokens, "output_tokens", res.usage.OutputTokens,
		"duration", time.Since(start).String())
	return res
}

const maxMessageLen = 2000

var categories = map[string]bool{
	"bug": true, "security": true, "performance": true, "style": true, "tests": true, "maintainability": true,
}

// validate keeps only well-formed findings that point into the batch's files.
// Whether the line is an added line is decided later by report.SelectFindings.
func validate(in []ResponseFinding, paths map[string]bool, limit int) ([]domain.Finding, int) {
	var out []domain.Finding
	dropped := 0
	for _, f := range in {
		p := strings.TrimPrefix(strings.TrimSpace(f.Path), "./")
		msg := strings.TrimSpace(f.Message)
		sev, err := domain.ParseSeverity(f.Severity)
		if !paths[p] || f.Line < 1 || msg == "" || err != nil || len(out) >= limit {
			dropped++
			continue
		}
		cat := strings.ToLower(strings.TrimSpace(f.Category))
		if !categories[cat] {
			cat = "maintainability"
		}
		out = append(out, domain.Finding{
			Source:     domain.SourceLLM,
			Path:       p,
			Line:       f.Line,
			Severity:   sev,
			Category:   cat,
			Message:    truncate(msg, maxMessageLen),
			Suggestion: truncate(strings.TrimSpace(f.Suggestion), maxMessageLen),
		})
	}
	return out, dropped
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// batchOverhead approximates the per-file framing added by the prompt template.
const batchOverhead = 32

// Batches groups files in order so that each batch's rendered size stays within
// maxChars. A file larger than the budget gets a batch of its own (files above
// max_patch_bytes were already skipped by report.SelectFiles).
func Batches(files []prompt.File, maxChars int) [][]prompt.File {
	var (
		out  [][]prompt.File
		cur  []prompt.File
		size int
	)
	for _, f := range files {
		n := len(f.Path) + len(f.Diff) + batchOverhead
		if len(cur) > 0 && size+n > maxChars {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, f)
		size += n
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}
