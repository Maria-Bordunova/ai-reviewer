package report

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// Hidden markers (see docs/CONTRACTS.md).
const (
	idMarkerPrefix      = "<!-- ai-reviewer:id="
	summaryMarkerPrefix = "<!-- ai-reviewer:summary"
	markerSuffix        = " -->"
)

var (
	idMarkerRe      = regexp.MustCompile(`<!-- ai-reviewer:id=([0-9a-f]{12}) -->`)
	summaryMarkerRe = regexp.MustCompile(`<!-- ai-reviewer:summary(?: sha=([0-9a-f]{7,64}))? -->`)
)

// FindingID is the stable identity of a finding: sha256(path|line|message)[:12] in hex.
// The message is trimmed so that whitespace noise does not defeat deduplication.
func FindingID(f domain.Finding) string {
	sum := sha256.Sum256([]byte(f.Path + "|" + strconv.Itoa(f.Line) + "|" + strings.TrimSpace(f.Message)))
	return hex.EncodeToString(sum[:])[:12]
}

// IDMarker returns the hidden marker embedded into an inline comment.
func IDMarker(id string) string {
	return idMarkerPrefix + id + markerSuffix
}

// SummaryMarker returns the hidden marker of the sticky summary comment.
func SummaryMarker(headSHA string) string {
	if headSHA == "" {
		return summaryMarkerPrefix + markerSuffix
	}
	return summaryMarkerPrefix + " sha=" + headSHA + markerSuffix
}

// ExtractIDs returns finding IDs found in a comment body.
func ExtractIDs(body string) []string {
	var out []string
	for _, m := range idMarkerRe.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// ExistingIDs collects finding IDs from previously posted bot comments.
func ExistingIDs(comments []domain.ExistingComment) map[string]struct{} {
	ids := map[string]struct{}{}
	for _, c := range comments {
		for _, id := range ExtractIDs(c.Body) {
			ids[id] = struct{}{}
		}
	}
	return ids
}

// IsSummary reports whether body is the bot's sticky summary comment.
// Only a marker at the very start counts, so quoted text elsewhere cannot spoof it.
func IsSummary(body string) bool {
	loc := summaryMarkerRe.FindStringIndex(body)
	return loc != nil && loc[0] == 0
}

// SummarySHA returns the head SHA recorded in the summary marker, if any.
func SummarySHA(body string) (string, bool) {
	if !IsSummary(body) {
		return "", false
	}
	m := summaryMarkerRe.FindStringSubmatch(body)
	if m[1] == "" {
		return "", false
	}
	return m[1], true
}

// sanitize neutralizes text coming from the LLM, the linter or the PR before it is
// embedded into a comment: HTML comment openers are escaped, so the text cannot
// forge or hide our markers.
func sanitize(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "<!--", "&lt;!--")
}
