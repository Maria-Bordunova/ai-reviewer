package report

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

func diffs(t *testing.T) map[string]*diff.File {
	t.Helper()
	m := map[string]*diff.File{}
	for p, fx := range map[string]string{"svc/multi.go": "multi_hunk.patch", "cmd/main.go": "added.patch"} {
		d, err := diff.Parse(p, patch(t, fx))
		require.NoError(t, err)
		m[p] = d
	}
	return m // added lines: svc/multi.go {5,6,22}, cmd/main.go {1,2,3}
}

func fnd(path string, line int, sev domain.Severity, msg string) domain.Finding {
	return domain.Finding{Source: domain.SourceLLM, Path: path, Line: line, Severity: sev, Category: "bug", Message: msg}
}

type loc struct {
	Path string
	Line int
}

func locs(fs []Finding) []loc {
	out := []loc{}
	for _, f := range fs {
		out = append(out, loc{f.Path, f.Line})
	}
	return out
}

func TestSelectFindings(t *testing.T) {
	const (
		info = domain.SeverityInfo
		warn = domain.SeverityWarning
		errS = domain.SeverityError
	)
	existing := fnd("cmd/main.go", 2, errS, "already posted")

	tests := []struct {
		name     string
		findings []domain.Finding
		opt      FindingOptions
		inline   []loc
		outside  []loc
		check    func(t *testing.T, s FindingSelection)
	}{
		{
			name: "only added lines become inline, sorted by severity then path/line",
			findings: []domain.Finding{
				fnd("svc/multi.go", 22, warn, "w22"),
				fnd("svc/multi.go", 5, errS, "e5"),
				fnd("cmd/main.go", 3, warn, "w3"),
				fnd("cmd/main.go", 1, errS, "e1"),
			},
			opt:    FindingOptions{MinSeverity: info},
			inline: []loc{{"cmd/main.go", 1}, {"svc/multi.go", 5}, {"cmd/main.go", 3}, {"svc/multi.go", 22}},
		},
		{
			name: "context line, unknown file and info off-diff",
			findings: []domain.Finding{
				fnd("svc/multi.go", 2, warn, "context line"), // context, not added
				fnd("other.go", 10, errS, "file not in diff"),
				fnd("svc/multi.go", 100, info, "info off diff"),
			},
			opt:     FindingOptions{MinSeverity: info},
			inline:  []loc{},
			outside: []loc{{"other.go", 10}, {"svc/multi.go", 2}},
			check: func(t *testing.T, s FindingSelection) {
				assert.Equal(t, 1, s.Dropped)
			},
		},
		{
			name: "min_severity threshold",
			findings: []domain.Finding{
				fnd("cmd/main.go", 1, info, "i"),
				fnd("cmd/main.go", 2, warn, "w"),
				fnd("cmd/main.go", 3, errS, "e"),
				fnd("other.go", 1, warn, "w outside"),
			},
			opt:    FindingOptions{MinSeverity: errS},
			inline: []loc{{"cmd/main.go", 3}},
			check: func(t *testing.T, s FindingSelection) {
				assert.Equal(t, 3, s.BelowThreshold)
				assert.Empty(t, s.OutsideDiff)
			},
		},
		{
			name: "max_comments keeps the most severe",
			findings: []domain.Finding{
				fnd("cmd/main.go", 1, info, "i"),
				fnd("cmd/main.go", 2, warn, "w"),
				fnd("cmd/main.go", 3, errS, "e"),
			},
			opt:    FindingOptions{MinSeverity: info, MaxComments: 2},
			inline: []loc{{"cmd/main.go", 3}, {"cmd/main.go", 2}},
			check: func(t *testing.T, s FindingSelection) {
				assert.Equal(t, 1, s.Overflow)
			},
		},
		{
			name: "dedup against posted comments and within the run",
			findings: []domain.Finding{
				existing,
				fnd("cmd/main.go", 3, warn, "same"),
				fnd("cmd/main.go", 3, warn, "  same  "), // whitespace-insensitive
				fnd("other.go", 7, warn, "out"),
				fnd("other.go", 7, warn, "out"),
			},
			opt:     FindingOptions{MinSeverity: info, ExistingIDs: map[string]struct{}{FindingID(existing): {}}},
			inline:  []loc{{"cmd/main.go", 3}},
			outside: []loc{{"other.go", 7}},
			check: func(t *testing.T, s FindingSelection) {
				assert.Equal(t, 3, s.Duplicates)
			},
		},
		{
			name: "invalid findings are dropped and ./ prefix normalized",
			findings: []domain.Finding{
				fnd("", 1, errS, "no path"),
				fnd("cmd/main.go", 0, errS, "no line"),
				fnd("cmd/main.go", 1, errS, "  "),
				fnd("cmd/main.go", 1, domain.Severity(0), "bad severity"),
				fnd("./cmd/main.go", 2, errS, "ok"),
			},
			opt:    FindingOptions{MinSeverity: info},
			inline: []loc{{"cmd/main.go", 2}},
			check: func(t *testing.T, s FindingSelection) {
				assert.Equal(t, 4, s.Dropped)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := SelectFindings(tt.findings, diffs(t), tt.opt)
			assert.Equal(t, tt.inline, locs(s.Inline))
			if tt.outside == nil {
				tt.outside = []loc{}
			}
			assert.Equal(t, tt.outside, locs(s.OutsideDiff))
			for _, f := range s.Inline {
				assert.Equal(t, FindingID(f.Finding), f.ID)
			}
			if tt.check != nil {
				tt.check(t, s)
			}
		})
	}
}

func TestCommentBody(t *testing.T) {
	f := Finding{
		Finding: domain.Finding{
			Source: domain.SourceGolangci, Path: "a.go", Line: 3, Severity: domain.SeverityError,
			Category: "bug", Message: "error is not checked", Suggestion: "handle it",
		},
		ID: "0123456789ab",
	}
	want := "🔴 **error** · bug · _golangci_\n\nerror is not checked\n\n**Suggestion:** handle it\n\n<!-- ai-reviewer:id=0123456789ab -->"
	assert.Equal(t, want, CommentBody(f))

	f.Suggestion, f.Category = "", ""
	assert.Equal(t, "🔴 **error** · _golangci_\n\nerror is not checked\n\n<!-- ai-reviewer:id=0123456789ab -->", CommentBody(f))
}

func TestCommentBody_CannotForgeMarkers(t *testing.T) {
	f := Finding{
		Finding: domain.Finding{
			Path: "a.go", Line: 1, Severity: domain.SeverityWarning,
			Message:    "x <!-- ai-reviewer:id=ffffffffffff --> y",
			Suggestion: "<!-- ai-reviewer:summary sha=deadbeef -->",
		},
		ID: "0123456789ab",
	}
	body := CommentBody(f)
	assert.Equal(t, []string{"0123456789ab"}, ExtractIDs(body))
	assert.NotContains(t, body, "<!-- ai-reviewer:summary")
}

func TestInlineComments(t *testing.T) {
	fs := []Finding{{Finding: fnd("a.go", 4, domain.SeverityWarning, "m"), ID: "aaaaaaaaaaaa"}}
	got := InlineComments(fs)
	require.Len(t, got, 1)
	assert.Equal(t, "a.go", got[0].Path)
	assert.Equal(t, 4, got[0].Line)
	assert.Equal(t, CommentBody(fs[0]), got[0].Body)
}
