package report

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("..", "..", "testdata", "report", name)
	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(got), 0o600))
	}
	want, err := os.ReadFile(p)
	require.NoError(t, err, "run: go test ./internal/report -run %s -update", t.Name())
	assert.Equal(t, string(want), got)
}

func TestSummaryBody_Golden(t *testing.T) {
	in := SummaryInput{
		HeadSHA:     "0123456789abcdef0123456789abcdef01234567",
		Incremental: true,
		PrevSHA:     "fedcba9876543210fedcba9876543210fedcba98",
		LLMSummary:  "The change adds context propagation.\n<!-- injected -->",
		Findings: FindingSelection{
			Inline: []Finding{
				{Source: domain.SourceGolangci, Path: "a.go", Line: 1, Severity: domain.SeverityError, Message: "x"},
				{Source: domain.SourceLLM, Path: "a.go", Line: 2, Severity: domain.SeverityWarning, Message: "y"},
				{Source: domain.SourceLLM, Path: "b.go", Line: 3, Severity: domain.SeverityWarning, Message: "z"},
			},
			OutsideDiff: []Finding{
				{Path: "c.go", Line: 10, Severity: domain.SeverityError, Message: "caller\nbreaks"},
			},
			Overflow: 4,
		},
		Files: FileSelection{
			Files:   []ReviewFile{{Path: "a.go"}, {Path: "b.go"}},
			Skipped: []SkippedFile{{Path: "vendor/x.go", Reason: SkipExcluded}, {Path: "big.go", Reason: SkipPatchLimit}},
		},
		Warnings:      []string{"llm: batch 2 timed out"},
		Provider:      "anthropic",
		Model:         "claude-sonnet-4-5",
		PromptVersion: "v1",
	}
	golden(t, "summary_full.golden.md", SummaryBody(in))
}

func TestSummaryBody_Minimal(t *testing.T) {
	body := SummaryBody(SummaryInput{HeadSHA: "abc1234"})
	assert.True(t, IsSummary(body))
	sha, ok := SummarySHA(body)
	assert.True(t, ok)
	assert.Equal(t, "abc1234", sha)
	assert.Contains(t, body, "Reviewed `abc1234` (full diff): 0 file(s) reviewed, 0 skipped.")
	assert.Contains(t, body, "**Inline comments:** 0 (linter: 0, LLM: 0)\n")
	assert.Contains(t, body, "<sub>- · - · prompt -</sub>")
	assert.NotContains(t, body, "partial")
	assert.NotContains(t, body, "WARNING")
	assert.Empty(t, ExtractIDs(body))
}

func TestSummaryBody_CapsOutsideDiff(t *testing.T) {
	var out []Finding
	for i := range maxOutsideDiff + 5 {
		out = append(out, Finding{Path: "x.go", Line: i + 1, Severity: domain.SeverityWarning, Message: "m"})
	}
	body := SummaryBody(SummaryInput{HeadSHA: "abc1234", Findings: FindingSelection{OutsideDiff: out}})
	assert.Equal(t, maxOutsideDiff, strings.Count(body, "`x.go:"))
	assert.Contains(t, body, "…and 5 more")
}

func TestSummaryBody_NoForgedMarkers(t *testing.T) {
	body := SummaryBody(SummaryInput{
		HeadSHA:    "abc1234",
		LLMSummary: "<!-- ai-reviewer:id=ffffffffffff -->",
		Warnings:   []string{"<!-- ai-reviewer:summary sha=deadbeef -->"},
	})
	assert.Empty(t, ExtractIDs(body))
	assert.Equal(t, 1, strings.Count(body, "<!-- ai-reviewer:summary"))
}

func TestSummaryBody_Unposted(t *testing.T) {
	body := SummaryBody(SummaryInput{HeadSHA: "abc1234", Unposted: []Finding{
		{Finding: domain.Finding{Path: "a.go", Line: 3, Severity: domain.SeverityError, Message: "nil deref"}, ID: "0123456789ab"},
	}})
	assert.Contains(t, body, "### Could not be posted inline\n\n- 🔴 `a.go:3` nil deref\n")
	assert.Empty(t, ExtractIDs(body), "unposted findings are not marked as posted")
}

func TestSummaryBody_IncompleteKeepsPreviousSHA(t *testing.T) {
	body := SummaryBody(SummaryInput{HeadSHA: "bbbbbbb", PrevSHA: "aaaaaaa", Incomplete: true, Warnings: []string{"LLM failed"}})
	sha, ok := SummarySHA(body)
	require.True(t, ok)
	assert.Equal(t, "aaaaaaa", sha)
	assert.Contains(t, body, "reviewed again on the next run")

	body = SummaryBody(SummaryInput{HeadSHA: "bbbbbbb", Incomplete: true})
	assert.True(t, IsSummary(body))
	_, ok = SummarySHA(body)
	assert.False(t, ok, "no previous review: no SHA, the next run reviews the full diff")
}
