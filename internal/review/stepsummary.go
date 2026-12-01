package review

import (
	"fmt"
	"strings"
	"time"
)

// Markdown renders the run report for $GITHUB_STEP_SUMMARY (ADR-0001 §4.10):
// provider, model, prompt version, files, findings by source, tokens, stage
// durations, what was published and the warnings.
func (r Result) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## 🤖 AI review: %s/%s#%d\n\n", r.Owner, r.Repo, r.Number)
	if r.Skipped != "" {
		fmt.Fprintf(&b, "Skipped: %s.\n", oneLine(r.Skipped))
		writeWarnings(&b, r.Warnings)
		return b.String()
	}

	scope := "full diff"
	if r.Incremental {
		scope = "changes since `" + short(r.PrevSHA) + "`"
	}
	files := fmt.Sprintf("%d reviewed, %d skipped", len(r.Files.Files), len(r.Files.Skipped))
	if r.Files.Partial() {
		files += " (partial: limits exceeded)"
	}
	fs := r.Findings
	b.WriteString("| | |\n|---|---|\n")
	row(&b, "Provider / model", fmt.Sprintf("%s / %s (prompt %s)", orDash(r.Provider), orDash(r.Model), orDash(r.PromptVersion)))
	row(&b, "Head", fmt.Sprintf("`%s` (%s)", short(r.HeadSHA), scope))
	row(&b, "Files", files)
	row(&b, "Findings", fmt.Sprintf("linter %d, LLM %d → %d inline, %d outside the diff, %d duplicate, %d below min_severity, %d over max_comments",
		r.LinterFindings, r.LLMFindings, len(fs.Inline), len(fs.OutsideDiff), fs.Duplicates, fs.BelowThreshold, fs.Overflow))
	row(&b, "Tokens", fmt.Sprintf("%d in / %d out", r.InputTokens, r.OutputTokens))
	row(&b, "Duration", stages(r.Stages))
	row(&b, "Published", fmt.Sprintf("review %s, summary %s", mark(r.ReviewPosted), mark(r.SummaryPosted)))
	if r.Incomplete {
		row(&b, "Incomplete", "the LLM review did not run; the next run reviews these changes again")
	}
	writeWarnings(&b, r.Warnings)
	return b.String()
}

func row(b *strings.Builder, k, v string) {
	fmt.Fprintf(b, "| %s | %s |\n", k, strings.ReplaceAll(v, "|", `\|`))
}

func writeWarnings(b *strings.Builder, ws []string) {
	if len(ws) == 0 {
		return
	}
	b.WriteString("\n### Warnings\n\n")
	for _, w := range ws {
		b.WriteString("- " + oneLine(w) + "\n")
	}
}

func stages(ss []Stage) string {
	if len(ss) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(ss))
	for _, s := range ss {
		parts = append(parts, s.Name+" "+s.Duration.Round(time.Millisecond).String())
	}
	return strings.Join(parts, " · ")
}

func mark(ok bool) string {
	if ok {
		return "✅"
	}
	return "—"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
