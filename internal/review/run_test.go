package review_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/report"
	"github.com/Maria-Bordunova/ai-reviewer/internal/review"
)

// fakeVCS is an in-memory pull request: it keeps posted reviews and the summary,
// so consecutive runs see each other's output like on GitHub.
type fakeVCS struct {
	mu       sync.Mutex
	pr       domain.PullRequest
	compare  map[string]domain.Comparison // "base...head"
	reviews  []postedReview
	summary  string
	nSummary int // UpsertSummary calls

	getErr, listErr, reviewErr, summaryErr, compareErr error
}

type postedReview struct {
	Body     string
	Comments []domain.InlineComment
}

func (f *fakeVCS) GetPullRequest(_ context.Context, owner, repo string, n int) (domain.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return domain.PullRequest{}, f.getErr
	}
	if owner != f.pr.Owner || repo != f.pr.Repo || n != f.pr.Number {
		return domain.PullRequest{}, fmt.Errorf("unexpected PR %s/%s#%d", owner, repo, n)
	}
	return f.pr, nil
}

func (f *fakeVCS) ListBotComments(context.Context, domain.PullRequest) ([]domain.ExistingComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []domain.ExistingComment
	for _, r := range f.reviews {
		for _, c := range r.Comments {
			out = append(out, domain.ExistingComment{Path: c.Path, Line: c.Line, Body: c.Body})
		}
	}
	if f.summary != "" {
		out = append(out, domain.ExistingComment{Body: f.summary})
	}
	return out, nil
}

func (f *fakeVCS) CreateReview(_ context.Context, _ domain.PullRequest, body string, comments []domain.InlineComment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reviewErr != nil {
		return f.reviewErr
	}
	f.reviews = append(f.reviews, postedReview{Body: body, Comments: comments})
	return nil
}

func (f *fakeVCS) UpsertSummary(_ context.Context, _ domain.PullRequest, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.summaryErr != nil {
		return f.summaryErr
	}
	f.summary = body
	f.nSummary++
	return nil
}

func (f *fakeVCS) CompareCommits(_ context.Context, _ domain.PullRequest, base, head string) (domain.Comparison, error) {
	if f.compareErr != nil {
		return domain.Comparison{}, f.compareErr
	}
	c, ok := f.compare[base+"..."+head]
	if !ok {
		return domain.Comparison{}, errors.New("404 not found")
	}
	return c, nil
}

func (f *fakeVCS) comments() []domain.InlineComment {
	var out []domain.InlineComment
	for _, r := range f.reviews {
		out = append(out, r.Comments...)
	}
	return out
}

// fakeLinter returns findings for the files it is given.
type fakeLinter struct {
	byPath map[string][]domain.Finding
	err    error
	calls  []domain.PullRequest
}

func (l *fakeLinter) Run(_ context.Context, pr domain.PullRequest) ([]domain.Finding, error) {
	l.calls = append(l.calls, pr)
	if l.err != nil {
		return nil, l.err
	}
	var out []domain.Finding
	for _, f := range pr.Files {
		out = append(out, l.byPath[f.Path]...)
	}
	return out, nil
}

// fakeLLM returns findings for the files it is given.
type fakeLLM struct {
	byPath   map[string][]domain.Finding
	warnings []string
	err      error
	calls    []domain.LLMInput
}

func (m *fakeLLM) Review(_ context.Context, in domain.LLMInput) (domain.LLMOutput, error) {
	m.calls = append(m.calls, in)
	out := domain.LLMOutput{Summary: "Looks mostly fine.", InputTokens: 1000, OutputTokens: 100, Warnings: m.warnings}
	if m.err != nil {
		return out, m.err
	}
	for _, f := range in.Files {
		out.Findings = append(out.Findings, m.byPath[f.Path]...)
	}
	return out, nil
}

// addedPatch is a patch that adds n lines to a new file.
func addedPatch(n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", n)
	for i := range n {
		fmt.Fprintf(&b, "+line %d\n", i+1)
	}
	return b.String()
}

const (
	head1 = "1111111111111111111111111111111111111111"
	head2 = "2222222222222222222222222222222222222222"
	base  = "0000000000000000000000000000000000000000"
)

func lintF(path string, line int, msg string) domain.Finding {
	return domain.Finding{Source: domain.SourceGolangci, Path: path, Line: line, Severity: domain.SeverityWarning, Category: "bug", Message: msg}
}

func llmF(path string, line int, sev domain.Severity, msg string) domain.Finding {
	return domain.Finding{Source: domain.SourceLLM, Path: path, Line: line, Severity: sev, Category: "bug", Message: msg}
}

type fixture struct {
	vcs    *fakeVCS
	linter *fakeLinter
	llm    *fakeLLM
	opts   review.Options
}

func newFixture() *fixture {
	return &fixture{
		vcs: &fakeVCS{pr: domain.PullRequest{
			Owner: "o", Repo: "r", Number: 7, Title: "Add cache", BaseSHA: base, HeadSHA: head1,
			Files: []domain.ChangedFile{
				{Path: "a.go", Status: domain.FileAdded, Patch: addedPatch(5)},
				{Path: "vendor/x/x.go", Status: domain.FileAdded, Patch: addedPatch(1)},
				{Path: "README.md", Status: domain.FileModified, Patch: "@@ -1,1 +1,2 @@\n title\n+more\n"},
			},
		}},
		linter: &fakeLinter{byPath: map[string][]domain.Finding{
			"a.go": {lintF("a.go", 2, "error return value is not checked (errcheck)")},
		}},
		llm: &fakeLLM{byPath: map[string][]domain.Finding{
			"a.go": {
				llmF("a.go", 3, domain.SeverityError, "nil map write"),
				llmF("a.go", 40, domain.SeverityWarning, "caller ignores the result"), // outside the diff
				llmF("a.go", 4, domain.SeverityInfo, "consider a comment"),            // below min_severity
			},
			"README.md": {llmF("README.md", 2, domain.SeverityWarning, "typo")},
		}},
		opts: review.Options{
			Owner: "o", Repo: "r", Number: 7, HeadSHA: head1,
			Files:       report.FileLimits{Exclude: []string{"vendor/**"}, MaxFiles: 50, MaxPatchBytes: 64 * 1024},
			MinSeverity: domain.SeverityWarning, MaxComments: 20,
			Rules: "wrap errors", Language: "ru",
			Provider: "googleai", Model: "gemini-3.7-flash", PromptVersion: "v1",
		},
	}
}

func (fx *fixture) run(t *testing.T) review.Result {
	t.Helper()
	return review.Run(context.Background(), review.Deps{VCS: fx.vcs, Linter: fx.linter, LLM: fx.llm}, fx.opts)
}

func TestRun_FullPath(t *testing.T) {
	fx := newFixture()
	res := fx.run(t)

	assert.Empty(t, res.Skipped)
	assert.Empty(t, res.Warnings)
	assert.False(t, res.Incremental)
	assert.False(t, res.Incomplete)
	assert.True(t, res.ReviewPosted)
	assert.True(t, res.SummaryPosted)

	// Filter: vendor excluded, both other files reviewed.
	assert.Len(t, res.Files.Files, 2)
	require.Len(t, res.Files.Skipped, 1)
	assert.Equal(t, report.SkipExcluded, res.Files.Skipped[0].Reason)

	// Linter runs first; the LLM gets its findings, rules and language.
	require.Len(t, fx.linter.calls, 1)
	assert.Equal(t, base, fx.linter.calls[0].BaseSHA)
	require.Len(t, fx.llm.calls, 1)
	in := fx.llm.calls[0]
	assert.Equal(t, []domain.Finding{lintF("a.go", 2, "error return value is not checked (errcheck)")}, in.LinterFindings)
	assert.Equal(t, "wrap errors", in.Rules)
	assert.Equal(t, "ru", in.Language)
	assert.Equal(t, "Add cache", in.PR.Title)
	assert.Len(t, in.Files, 2)

	// Selection: error first, then warnings by path; one outside the diff; one below threshold.
	assert.Equal(t, 1, res.LinterFindings)
	assert.Equal(t, 4, res.LLMFindings)
	require.Len(t, fx.vcs.reviews, 1, "exactly one review")
	cs := fx.vcs.comments()
	require.Len(t, cs, 3)
	assert.Equal(t, [][2]any{{"a.go", 3}, {"README.md", 2}, {"a.go", 2}},
		[][2]any{{cs[0].Path, cs[0].Line}, {cs[1].Path, cs[1].Line}, {cs[2].Path, cs[2].Line}})
	assert.Len(t, res.Findings.OutsideDiff, 1)
	assert.Equal(t, 1, res.Findings.BelowThreshold)
	assert.Contains(t, fx.vcs.reviews[0].Body, "3 inline comment(s)")

	// Summary: sticky, marker with the head SHA, LLM text, off-diff finding.
	sha, ok := report.SummarySHA(fx.vcs.summary)
	require.True(t, ok)
	assert.Equal(t, head1, sha)
	assert.Contains(t, fx.vcs.summary, "Looks mostly fine.")
	assert.Contains(t, fx.vcs.summary, "`a.go:40` caller ignores the result")

	// Step summary.
	md := res.Markdown()
	for _, want := range []string{
		"o/r#7", "googleai / gemini-3.7-flash (prompt v1)", "full diff", "2 reviewed, 1 skipped",
		"linter 1, LLM 4 → 3 inline, 1 outside the diff", "1000 in / 100 out", "fetch ", "linter ", "llm ", "publish ",
		"review ✅, summary ✅",
	} {
		assert.Contains(t, md, want)
	}
	assert.NotContains(t, md, "### Warnings")
}

// A new push: only the changes since the reviewed head are reviewed, nothing is
// posted twice, and the single summary is updated.
func TestRun_RepeatedPushReviewsOnlyTheDelta(t *testing.T) {
	fx := newFixture()
	fx.run(t)
	require.Len(t, fx.vcs.comments(), 3)

	// Push 2: b.go added; a.go unchanged; main.go comes from merging the base branch.
	fx.vcs.pr.HeadSHA = head2
	fx.vcs.pr.Files = append(fx.vcs.pr.Files, domain.ChangedFile{Path: "b.go", Status: domain.FileAdded, Patch: addedPatch(2)})
	fx.vcs.compare = map[string]domain.Comparison{head1 + "..." + head2: {Status: domain.CompareAhead, Files: []domain.ChangedFile{
		{Path: "b.go", Status: domain.FileAdded, Patch: addedPatch(2)},
		{Path: "main.go", Status: domain.FileModified, Patch: "@@ -1 +1 @@\n-x\n+y\n"},
	}}}
	fx.llm.byPath["b.go"] = []domain.Finding{llmF("b.go", 1, domain.SeverityWarning, "unused parameter")}
	fx.opts.HeadSHA = head2

	res := fx.run(t)
	assert.Empty(t, res.Warnings)
	assert.True(t, res.Incremental)
	assert.Equal(t, head1, res.PrevSHA)

	require.Len(t, fx.llm.calls, 2)
	files := fx.llm.calls[1].Files
	require.Len(t, files, 1, "only the delta, without files from the base branch")
	assert.Equal(t, "b.go", files[0].Path)
	assert.Equal(t, head1, fx.linter.calls[1].BaseSHA, "the linter reports only issues since the previous review")

	require.Len(t, fx.vcs.reviews, 2)
	assert.Equal(t, []domain.InlineComment{fx.vcs.reviews[1].Comments[0]}, fx.vcs.reviews[1].Comments)
	assert.Equal(t, "b.go", fx.vcs.reviews[1].Comments[0].Path)
	assert.Equal(t, 2, fx.vcs.nSummary, "the summary is updated, not duplicated")
	sha, _ := report.SummarySHA(fx.vcs.summary)
	assert.Equal(t, head2, sha)
	assert.Contains(t, fx.vcs.summary, "changes since `1111111`")
	assert.Contains(t, res.Markdown(), "changes since `1111111`")

	// The same head again (re-run, label re-added): nothing to do.
	res = fx.run(t)
	assert.Contains(t, res.Skipped, "already reviewed")
	assert.Len(t, fx.llm.calls, 2)
	assert.Equal(t, 2, fx.vcs.nSummary)
	assert.Contains(t, res.Markdown(), "Skipped: head 2222222 was already reviewed.")
}

// After a force push the previous head is not an ancestor: the full diff is
// reviewed again and the markers prevent duplicate comments.
func TestRun_RewrittenHistoryFallsBackToFullDiff(t *testing.T) {
	for name, setup := range map[string]func(*fakeVCS){
		"diverged": func(v *fakeVCS) {
			v.compare = map[string]domain.Comparison{head1 + "..." + head2: {Status: domain.CompareDiverged}}
		},
		"compare fails":   func(v *fakeVCS) { v.compareErr = errors.New("404 No common ancestor") },
		"prev is unknown": func(*fakeVCS) {},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture()
			fx.run(t)
			fx.vcs.pr.HeadSHA, fx.opts.HeadSHA = head2, head2
			setup(fx.vcs)

			res := fx.run(t)
			assert.False(t, res.Incremental)
			assert.Len(t, fx.llm.calls[1].Files, 2, "full diff")
			assert.Equal(t, 3, res.Findings.Duplicates)
			assert.Len(t, fx.vcs.reviews, 1, "no new review: everything was already posted")
			assert.False(t, res.ReviewPosted)
			assert.True(t, res.SummaryPosted)
		})
	}
}

// Lines brought into a PR file by merging the base branch are new since the
// previous head but not part of the PR diff: GitHub would reject comments there.
func TestRun_IncrementalKeepsCommentsOnPRDiffLines(t *testing.T) {
	fx := newFixture()
	fx.vcs.summary = report.SummaryBody(report.SummaryInput{HeadSHA: head1})
	fx.vcs.pr.HeadSHA, fx.opts.HeadSHA = head2, head2
	fx.vcs.pr.Files = []domain.ChangedFile{{Path: "c.go", Status: domain.FileModified, Patch: "@@ -1,2 +1,3 @@\n x\n+pr line\n y\n"}}
	fx.vcs.compare = map[string]domain.Comparison{head1 + "..." + head2: {Status: domain.CompareAhead, Files: []domain.ChangedFile{
		{Path: "c.go", Status: domain.FileModified, Patch: "@@ -1,1 +1,3 @@\n x\n+pr line\n+merged from main\n"},
	}}}
	fx.llm.byPath = map[string][]domain.Finding{"c.go": {
		llmF("c.go", 2, domain.SeverityWarning, "on the PR line"),
		llmF("c.go", 3, domain.SeverityWarning, "on the merged line"),
	}}

	res := fx.run(t)
	require.True(t, res.Incremental)
	cs := fx.vcs.comments()
	require.Len(t, cs, 1)
	assert.Equal(t, 2, cs[0].Line)
	require.Len(t, res.Findings.OutsideDiff, 1)
	assert.Equal(t, 3, res.Findings.OutsideDiff[0].Line)
}

func TestRun_LLMFailureIsFailOpen(t *testing.T) {
	fx := newFixture()
	fx.llm.err = errors.New("llm: all 1 batch(es) failed: 503")
	fx.llm.warnings = []string{"LLM batch 1/1 (a.go, README.md) skipped: 503"}

	res := fx.run(t)
	assert.True(t, res.Incomplete)
	assert.Len(t, res.Warnings, 2)
	assert.Contains(t, res.Warnings[1], "LLM review did not complete")

	// The linter findings are still published.
	require.Len(t, fx.vcs.comments(), 1)
	assert.Contains(t, fx.vcs.comments()[0].Body, "errcheck")
	assert.True(t, res.SummaryPosted)
	assert.Contains(t, fx.vcs.summary, "LLM review did not complete")
	assert.Contains(t, fx.vcs.summary, "reviewed again on the next run")
	_, ok := report.SummarySHA(fx.vcs.summary)
	assert.False(t, ok, "the head is not recorded as reviewed")
	assert.Contains(t, res.Markdown(), "### Warnings")
	assert.Contains(t, res.Markdown(), "Incomplete")
}

func TestRun_NoLLMConfigured(t *testing.T) {
	fx := newFixture()
	fx.opts.Warnings = []string{"LLM review disabled: AI_REVIEW_API_KEY is not set"}
	res := review.Run(context.Background(), review.Deps{VCS: fx.vcs, Linter: fx.linter}, fx.opts)
	assert.True(t, res.Incomplete)
	assert.Equal(t, fx.opts.Warnings, res.Warnings)
	assert.Len(t, fx.vcs.comments(), 1, "linter findings only")
	assert.Contains(t, fx.vcs.summary, "AI_REVIEW_API_KEY is not set")
}

func TestRun_LinterFailureStillRunsLLM(t *testing.T) {
	fx := newFixture()
	fx.linter.err = errors.New("golangci-lint: base commit 0000000 is not in the checkout")
	res := fx.run(t)
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "golangci-lint did not complete")
	require.Len(t, fx.llm.calls, 1)
	assert.Empty(t, fx.llm.calls[0].LinterFindings)
	assert.False(t, res.Incomplete)
	assert.Len(t, fx.vcs.comments(), 2)
}

func TestRun_Limits(t *testing.T) {
	fx := newFixture()
	fx.opts.Files.MaxFiles = 1
	fx.opts.MaxComments = 1
	res := fx.run(t)

	assert.True(t, res.Files.Partial())
	assert.Len(t, res.Files.Files, 1)
	assert.Equal(t, "a.go", fx.llm.calls[0].Files[0].Path)
	require.Len(t, fx.vcs.comments(), 1)
	assert.Equal(t, 3, fx.vcs.comments()[0].Line, "the most severe finding wins")
	assert.Equal(t, 1, res.Findings.Overflow)
	assert.Contains(t, fx.vcs.summary, "partial")
	assert.Contains(t, fx.vcs.summary, "1 more hidden by `max_comments`")
	assert.Contains(t, res.Markdown(), "partial: limits exceeded")
}

func TestRun_RejectedReviewGoesToSummary(t *testing.T) {
	fx := newFixture()
	fx.vcs.reviewErr = fmt.Errorf("github: create review: %w: 422 Line could not be resolved", review.ErrReviewRejected)
	res := fx.run(t)

	assert.False(t, res.ReviewPosted)
	assert.Len(t, res.Unposted, 3)
	assert.Contains(t, res.Warnings[0], "GitHub rejected the inline comments")
	assert.True(t, res.SummaryPosted)
	assert.Contains(t, fx.vcs.summary, "### Could not be posted inline")
	assert.Contains(t, fx.vcs.summary, "`a.go:3` nil map write")

	fx2 := newFixture()
	fx2.vcs.reviewErr = errors.New("502 bad gateway")
	res = fx2.run(t)
	assert.Contains(t, res.Warnings[0], "could not be posted")
	assert.Contains(t, fx2.vcs.summary, "### Could not be posted inline")
}

func TestRun_GitHubFailures(t *testing.T) {
	t.Run("pull request cannot be loaded", func(t *testing.T) {
		fx := newFixture()
		fx.vcs.getErr = errors.New("502")
		res := fx.run(t)
		assert.NotEmpty(t, res.Skipped)
		assert.Contains(t, res.Warnings[0], "cannot load the pull request")
		assert.Empty(t, fx.llm.calls)
		assert.Zero(t, fx.vcs.nSummary)
		assert.Contains(t, res.Markdown(), "### Warnings")
	})
	t.Run("previous comments cannot be loaded", func(t *testing.T) {
		fx := newFixture()
		fx.vcs.listErr = errors.New("502")
		res := fx.run(t)
		assert.NotEmpty(t, res.Skipped)
		assert.Empty(t, fx.llm.calls)
		assert.Empty(t, fx.vcs.reviews)
	})
	t.Run("summary cannot be published", func(t *testing.T) {
		fx := newFixture()
		fx.vcs.summaryErr = errors.New("502")
		res := fx.run(t)
		assert.True(t, res.ReviewPosted)
		assert.False(t, res.SummaryPosted)
		assert.Contains(t, res.Warnings[0], "summary comment could not be published")
		assert.Contains(t, res.Markdown(), "review ✅, summary —")
	})
}

func TestRun_HeadMovedSinceTheEvent(t *testing.T) {
	fx := newFixture()
	fx.opts.HeadSHA = head2
	res := fx.run(t)
	assert.Contains(t, res.Skipped, "moved on to 1111111")
	assert.Empty(t, fx.llm.calls)
	assert.Zero(t, fx.vcs.nSummary)
}

func TestRun_NothingToReview(t *testing.T) {
	fx := newFixture()
	fx.vcs.pr.Files = fx.vcs.pr.Files[1:2] // vendor only
	res := fx.run(t)
	assert.Empty(t, fx.linter.calls)
	assert.Empty(t, fx.llm.calls)
	assert.False(t, res.Incomplete, "nothing to review is a complete review")
	assert.Empty(t, fx.vcs.reviews)
	sha, ok := report.SummarySHA(fx.vcs.summary)
	require.True(t, ok)
	assert.Equal(t, head1, sha)
}

func TestRun_Canceled(t *testing.T) {
	fx := newFixture()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := review.Run(ctx, review.Deps{VCS: fx.vcs, Linter: fx.linter, LLM: fx.llm}, fx.opts)
	assert.Empty(t, fx.vcs.reviews)
	assert.Contains(t, strings.Join(res.Warnings, "\n"), "canceled before publishing")
}
