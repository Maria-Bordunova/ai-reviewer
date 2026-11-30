package report

import (
	"fmt"
	"strings"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// SummaryInput is everything the sticky summary comment shows.
type SummaryInput struct {
	HeadSHA       string
	Incremental   bool   // only the delta since PrevSHA was reviewed
	PrevSHA       string // set when Incremental
	LLMSummary    string // free text from the model (sanitized)
	Findings      FindingSelection
	Files         FileSelection
	Warnings      []string // fail-open problems: LLM/linter/API errors
	Provider      string
	Model         string
	PromptVersion string
}

// maxOutsideDiff caps the list of off-diff findings in the summary.
const maxOutsideDiff = 20

// SummaryBody renders the sticky summary comment. It always starts with the
// summary marker (so IsSummary/SummarySHA can find it), and contains no ID markers.
func SummaryBody(in SummaryInput) string {
	var b strings.Builder
	b.WriteString(SummaryMarker(in.HeadSHA) + "\n")
	b.WriteString("## 🤖 AI review\n\n")

	scope := "full diff"
	if in.Incremental && in.PrevSHA != "" {
		scope = "changes since `" + short(in.PrevSHA) + "`"
	}
	fmt.Fprintf(&b, "Reviewed `%s` (%s): %d file(s) reviewed, %d skipped.\n",
		short(in.HeadSHA), scope, len(in.Files.Files), len(in.Files.Skipped))
	if in.Files.Partial() {
		b.WriteString("\n> [!NOTE]\n> The review is **partial**: some files exceeded the limits (see below).\n")
	}

	if s := sanitize(in.LLMSummary); s != "" {
		b.WriteString("\n" + s + "\n")
	}

	fs := in.Findings
	bySource := map[string]int{}
	for _, f := range fs.Inline {
		bySource[f.Source]++
	}
	fmt.Fprintf(&b, "\n**Inline comments:** %d (linter: %d, LLM: %d)", len(fs.Inline),
		bySource[domain.SourceGolangci], bySource[domain.SourceLLM])
	if fs.Overflow > 0 {
		fmt.Fprintf(&b, ", %d more hidden by `max_comments`", fs.Overflow)
	}
	b.WriteString("\n")

	if len(fs.OutsideDiff) > 0 {
		b.WriteString("\n### Outside the changed lines\n\n")
		for i, f := range fs.OutsideDiff {
			if i == maxOutsideDiff {
				fmt.Fprintf(&b, "- …and %d more\n", len(fs.OutsideDiff)-maxOutsideDiff)
				break
			}
			fmt.Fprintf(&b, "- %s `%s:%d` %s\n", severityIcon[f.Severity], sanitize(f.Path), f.Line, oneLine(sanitize(f.Message)))
		}
	}

	if len(in.Files.Skipped) > 0 {
		b.WriteString("\n<details><summary>Skipped files</summary>\n\n")
		for _, s := range in.Files.Skipped {
			fmt.Fprintf(&b, "- `%s`: %s\n", sanitize(s.Path), s.Reason)
		}
		b.WriteString("\n</details>\n")
	}

	if len(in.Warnings) > 0 {
		b.WriteString("\n> [!WARNING]\n> Some checks did not complete (the PR is not blocked):\n")
		for _, w := range in.Warnings {
			b.WriteString("> - " + oneLine(sanitize(w)) + "\n")
		}
	}

	fmt.Fprintf(&b, "\n<sub>%s · %s · prompt %s</sub>\n", orDash(in.Provider), orDash(in.Model), orDash(in.PromptVersion))
	return b.String()
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
