package report

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// FindingOptions configures SelectFindings.
type FindingOptions struct {
	MinSeverity domain.Severity
	MaxComments int                 // 0 = unlimited
	ExistingIDs map[string]struct{} // IDs already posted (from ExistingIDs)
}

// Finding is a selected finding with its stable ID.
type Finding struct {
	domain.Finding
	ID string
}

// FindingSelection is the result of SelectFindings.
type FindingSelection struct {
	Inline         []Finding // to be posted as inline comments, most severe first
	OutsideDiff    []Finding // warning+ findings not on changed lines: shown in the summary
	BelowThreshold int       // dropped by min_severity
	Dropped        int       // off-diff findings below warning, or invalid
	Duplicates     int       // already posted or repeated within this run
	Overflow       int       // inline findings cut by max_comments
}

// SelectFindings decides what is published (ADR-0001 §4.3.6):
//  1. invalid findings (no path/line/message, unknown severity) are dropped;
//  2. findings below min_severity are dropped;
//  3. findings on lines not added by the diff go to OutsideDiff if severity ≥ warning, else dropped;
//  4. duplicates (same ID within the run or already posted) are dropped;
//  5. the rest is sorted by severity (desc), then path and line, and capped by max_comments.
func SelectFindings(findings []domain.Finding, diffs map[string]*diff.File, opt FindingOptions) FindingSelection {
	var sel FindingSelection
	seen := map[string]struct{}{}
	for id := range opt.ExistingIDs {
		seen[id] = struct{}{}
	}
	seenOutside := map[string]struct{}{}

	var inline []Finding
	for _, f := range findings {
		f.Path = strings.TrimPrefix(strings.TrimSpace(f.Path), "./")
		if f.Path == "" || f.Line <= 0 || strings.TrimSpace(f.Message) == "" || !f.Severity.Valid() {
			sel.Dropped++
			continue
		}
		if opt.MinSeverity.Valid() && f.Severity < opt.MinSeverity {
			sel.BelowThreshold++
			continue
		}
		sf := Finding{Finding: f, ID: FindingID(f)}

		d, ok := diffs[f.Path]
		if !ok || !d.IsAdded(f.Line) {
			if f.Severity < domain.SeverityWarning {
				sel.Dropped++
				continue
			}
			if _, dup := seenOutside[sf.ID]; dup {
				sel.Duplicates++
				continue
			}
			seenOutside[sf.ID] = struct{}{}
			sel.OutsideDiff = append(sel.OutsideDiff, sf)
			continue
		}

		if _, dup := seen[sf.ID]; dup {
			sel.Duplicates++
			continue
		}
		seen[sf.ID] = struct{}{}
		inline = append(inline, sf)
	}

	slices.SortStableFunc(inline, compareFindings)
	slices.SortStableFunc(sel.OutsideDiff, compareFindings)
	if opt.MaxComments > 0 && len(inline) > opt.MaxComments {
		sel.Overflow = len(inline) - opt.MaxComments
		inline = inline[:opt.MaxComments]
	}
	sel.Inline = inline
	return sel
}

func compareFindings(a, b Finding) int {
	return cmp.Or(
		cmp.Compare(b.Severity, a.Severity),
		cmp.Compare(a.Path, b.Path),
		cmp.Compare(a.Line, b.Line),
	)
}

var severityIcon = map[domain.Severity]string{
	domain.SeverityError:   "🔴",
	domain.SeverityWarning: "🟡",
	domain.SeverityInfo:    "🔵",
}

// CommentBody renders an inline comment with its hidden ID marker.
func CommentBody(f Finding) string {
	var b strings.Builder
	b.WriteString(severityIcon[f.Severity] + " **" + f.Severity.String() + "**")
	if c := sanitize(f.Category); c != "" {
		b.WriteString(" · " + c)
	}
	if f.Source != "" {
		b.WriteString(" · _" + sanitize(f.Source) + "_")
	}
	b.WriteString("\n\n" + sanitize(f.Message) + "\n")
	if s := sanitize(f.Suggestion); s != "" {
		b.WriteString("\n**Suggestion:** " + s + "\n")
	}
	b.WriteString("\n" + IDMarker(f.ID))
	return b.String()
}

// InlineComments converts selected findings to VCS inline comments.
func InlineComments(fs []Finding) []domain.InlineComment {
	out := make([]domain.InlineComment, 0, len(fs))
	for _, f := range fs {
		out = append(out, domain.InlineComment{Path: f.Path, Line: f.Line, Body: CommentBody(f)})
	}
	return out
}
