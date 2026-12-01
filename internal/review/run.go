package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/report"
)

// Deps are the adapters the pipeline runs on. Linter and LLM may be nil (disabled
// or unavailable); the ContextProvider of ADR-0002 is not wired in v1.
type Deps struct {
	VCS    VCS
	Linter Linter
	LLM    LLMReviewer
}

// Options configure one run. They are independent of the config file format:
// cmd/ maps config.Config into them.
type Options struct {
	Owner, Repo string
	Number      int
	// HeadSHA is the head from the triggering event. If the pull request has moved
	// on since (a newer push), the run is skipped: the newer run reviews it.
	HeadSHA string

	Files       report.FileLimits
	MinSeverity domain.Severity
	MaxComments int
	Rules       string
	Language    string

	// Shown in the summaries.
	Provider, Model, PromptVersion string

	// Warnings found before the run (e.g. the LLM could not be configured).
	Warnings []string
	Logger   *slog.Logger
}

// Stage is the duration of one pipeline stage.
type Stage struct {
	Name     string
	Duration time.Duration
}

// Result describes what a run did. Run never fails: problems are Warnings.
type Result struct {
	Owner, Repo string
	Number      int
	HeadSHA     string
	// Skipped is non-empty when nothing was reviewed or published, with the reason.
	Skipped string

	Incremental bool
	PrevSHA     string
	Incomplete  bool // the LLM layer failed: the next run reviews the same changes again

	Files          report.FileSelection
	Findings       report.FindingSelection
	Unposted       []report.Finding // inline findings moved to the summary after a rejected review
	LinterFindings int              // raw, before selection
	LLMFindings    int              // raw, before selection
	InputTokens    int
	OutputTokens   int

	Provider, Model, PromptVersion string

	ReviewPosted  bool
	SummaryPosted bool
	Warnings      []string
	Stages        []Stage
}

// Run executes the review pipeline (ADR-0001 §4.3):
//
//	PR and files → previous run (summary marker) → scope: full diff or prev..head
//	→ file filter → linter → LLM (receives the linter findings) → selection
//	→ one review with inline comments → sticky summary.
//
// The linter and the LLM run sequentially: the LLM prompt includes the linter
// findings so that the model does not repeat them.
//
// Run is fail-open: every error of an external service becomes a warning in the
// result (and in the summary, when it can still be published).
func Run(ctx context.Context, d Deps, o Options) Result {
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	r := &runner{d: d, o: o, log: log, res: Result{
		Owner: o.Owner, Repo: o.Repo, Number: o.Number, HeadSHA: o.HeadSHA,
		Provider: o.Provider, Model: o.Model, PromptVersion: o.PromptVersion,
		Warnings: append([]string(nil), o.Warnings...),
	}}
	r.run(ctx)
	return r.res
}

type runner struct {
	d          Deps
	o          Options
	log        *slog.Logger
	res        Result
	llmSummary string
}

func (r *runner) warn(ctx context.Context, msg string, err error) {
	w := msg
	if err != nil {
		w = fmt.Sprintf("%s: %v", msg, err)
	}
	r.log.WarnContext(ctx, w)
	r.res.Warnings = append(r.res.Warnings, w)
}

// stage measures a pipeline stage.
func (r *runner) stage(name string) func() {
	start := time.Now()
	return func() { r.res.Stages = append(r.res.Stages, Stage{Name: name, Duration: time.Since(start)}) }
}

func (r *runner) skip(ctx context.Context, reason string) {
	r.res.Skipped = reason
	r.log.InfoContext(ctx, "review skipped", "reason", reason)
}

func (r *runner) run(ctx context.Context) {
	done := r.stage("fetch")
	pr, existing, ok := r.fetch(ctx)
	if !ok {
		done()
		return
	}
	r.res.HeadSHA = pr.HeadSHA
	if prev, found := previousSHA(existing); found {
		r.res.PrevSHA = prev
	}
	if r.res.PrevSHA == pr.HeadSHA {
		done()
		r.skip(ctx, fmt.Sprintf("head %s was already reviewed", short(pr.HeadSHA)))
		return
	}
	files, fullDiffs := r.scope(ctx, pr)
	sel := report.SelectFiles(files, r.o.Files)
	r.res.Files = sel
	diffs := sel.Diffs()
	if r.res.Incremental {
		for p, d := range diffs {
			diffs[p] = d.IntersectAdded(fullDiffs[p])
		}
	}
	done()
	r.log.InfoContext(ctx, "files selected", "reviewed", len(sel.Files), "skipped", len(sel.Skipped),
		"incremental", r.res.Incremental, "prev_sha", short(r.res.PrevSHA))

	reviewed := make([]domain.ChangedFile, 0, len(sel.Files))
	for _, f := range sel.Files {
		reviewed = append(reviewed, f.ChangedFile)
	}
	var findings []domain.Finding
	if len(reviewed) > 0 {
		lint := r.lint(ctx, pr, reviewed)
		llm := r.llm(ctx, pr, reviewed, lint)
		findings = append(lint, llm...)
	}

	r.res.Findings = report.SelectFindings(findings, diffs, report.FindingOptions{
		MinSeverity: r.o.MinSeverity,
		MaxComments: r.o.MaxComments,
		ExistingIDs: report.ExistingIDs(existing),
	})
	r.publish(ctx, pr)
}

// fetch loads the pull request and the bot's previous comments. Without the
// comments deduplication is impossible, so the run stops rather than risk duplicates.
func (r *runner) fetch(ctx context.Context) (domain.PullRequest, []domain.ExistingComment, bool) {
	pr, err := r.d.VCS.GetPullRequest(ctx, r.o.Owner, r.o.Repo, r.o.Number)
	if err != nil {
		r.warn(ctx, "cannot load the pull request, nothing was reviewed", err)
		r.res.Skipped = "the pull request could not be loaded"
		return pr, nil, false
	}
	if r.o.HeadSHA != "" && pr.HeadSHA != r.o.HeadSHA {
		r.skip(ctx, fmt.Sprintf("the pull request moved on to %s since the event (%s); the run for the newer push reviews it",
			short(pr.HeadSHA), short(r.o.HeadSHA)))
		return pr, nil, false
	}
	existing, err := r.d.VCS.ListBotComments(ctx, pr)
	if err != nil {
		r.warn(ctx, "cannot load previous review comments, nothing was published to avoid duplicates", err)
		r.res.Skipped = "previous review comments could not be loaded"
		return pr, nil, false
	}
	return pr, existing, true
}

func previousSHA(existing []domain.ExistingComment) (string, bool) {
	for _, c := range existing {
		if c.Path == "" {
			if sha, ok := report.SummarySHA(c.Body); ok {
				return sha, true
			}
		}
	}
	return "", false
}

// scope returns the files to review: the full PR diff, or on a new push only what
// changed since the previously reviewed head (ADR-0001 §4.5). The second value
// holds the parsed full-PR patches, used to keep incremental findings on lines of
// the PR diff (lines brought in by merging the base branch are not part of it).
func (r *runner) scope(ctx context.Context, pr domain.PullRequest) ([]domain.ChangedFile, map[string]*diff.File) {
	prev := r.res.PrevSHA
	if prev == "" {
		return pr.Files, nil
	}
	cmp, err := r.d.VCS.CompareCommits(ctx, pr, prev, pr.HeadSHA)
	if err != nil {
		r.log.InfoContext(ctx, "previous head is not comparable, reviewing the full diff", "prev_sha", short(prev), "error", err)
		return pr.Files, nil
	}
	if cmp.Status != domain.CompareAhead && cmp.Status != domain.CompareIdentical {
		r.log.InfoContext(ctx, "history was rewritten since the previous review, reviewing the full diff",
			"prev_sha", short(prev), "status", cmp.Status)
		return pr.Files, nil
	}

	inPR := make(map[string]domain.ChangedFile, len(pr.Files))
	for _, f := range pr.Files {
		inPR[f.Path] = f
	}
	files := make([]domain.ChangedFile, 0, len(cmp.Files))
	full := make(map[string]*diff.File, len(cmp.Files))
	for _, f := range cmp.Files {
		pf, ok := inPR[f.Path]
		if !ok {
			continue // changed by a merge of the base branch, not by the PR
		}
		files = append(files, f)
		if d, err := diff.Parse(pf.Path, pf.Patch); err == nil {
			full[f.Path] = d
		}
	}
	r.res.Incremental = true
	return files, full
}

func (r *runner) lint(ctx context.Context, pr domain.PullRequest, files []domain.ChangedFile) []domain.Finding {
	if r.d.Linter == nil {
		return nil
	}
	defer r.stage("linter")()
	lintPR := pr
	lintPR.Files = files
	if r.res.Incremental {
		lintPR.BaseSHA = r.res.PrevSHA // report only issues introduced since the previous review
	}
	findings, err := r.d.Linter.Run(ctx, lintPR)
	if err != nil {
		r.warn(ctx, "golangci-lint did not complete", err)
		return nil
	}
	r.res.LinterFindings = len(findings)
	return findings
}

func (r *runner) llm(ctx context.Context, pr domain.PullRequest, files []domain.ChangedFile, lint []domain.Finding) []domain.Finding {
	if r.d.LLM == nil {
		r.res.Incomplete = true
		return nil
	}
	defer r.stage("llm")()
	out, err := r.d.LLM.Review(ctx, domain.LLMInput{
		PR: pr, Files: files, Rules: r.o.Rules, Language: r.o.Language, LinterFindings: lint,
	})
	r.res.InputTokens, r.res.OutputTokens = out.InputTokens, out.OutputTokens
	for _, w := range out.Warnings {
		r.warn(ctx, w, nil)
	}
	if err != nil {
		r.res.Incomplete = true
		r.warn(ctx, "LLM review did not complete", err)
		return nil
	}
	r.res.LLMFindings = len(out.Findings)
	r.llmSummary = out.Summary
	return out.Findings
}

func (r *runner) publish(ctx context.Context, pr domain.PullRequest) {
	defer r.stage("publish")()
	if ctx.Err() != nil {
		r.warn(ctx, "canceled before publishing", ctx.Err())
		return
	}
	inline := r.res.Findings.Inline
	if len(inline) > 0 {
		body := fmt.Sprintf("🤖 AI review of `%s`: %d inline comment(s). The summary is in the AI review comment of this pull request.",
			short(pr.HeadSHA), len(inline))
		err := r.d.VCS.CreateReview(ctx, pr, body, report.InlineComments(inline))
		switch {
		case err == nil:
			r.res.ReviewPosted = true
		case errors.Is(err, ErrReviewRejected):
			r.res.Unposted = inline
			r.warn(ctx, "GitHub rejected the inline comments, they are listed in the summary instead", err)
		default:
			r.res.Unposted = inline
			r.warn(ctx, "the review could not be posted, its comments are listed in the summary instead", err)
		}
	}

	body := report.SummaryBody(report.SummaryInput{
		HeadSHA:       pr.HeadSHA,
		Incremental:   r.res.Incremental,
		PrevSHA:       r.res.PrevSHA,
		Incomplete:    r.res.Incomplete,
		LLMSummary:    r.llmSummary,
		Findings:      r.res.Findings,
		Files:         r.res.Files,
		Warnings:      r.res.Warnings,
		Unposted:      r.res.Unposted,
		Provider:      r.o.Provider,
		Model:         r.o.Model,
		PromptVersion: r.o.PromptVersion,
	})
	if err := r.d.VCS.UpsertSummary(ctx, pr, body); err != nil {
		r.warn(ctx, "the summary comment could not be published", err)
		return
	}
	r.res.SummaryPosted = true
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
