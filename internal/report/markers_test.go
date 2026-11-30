package report

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

func TestFindingID(t *testing.T) {
	f := domain.Finding{Path: "a/b.go", Line: 42, Message: "unchecked error", Severity: domain.SeverityError}
	sum := sha256.Sum256([]byte("a/b.go|42|unchecked error"))
	want := hex.EncodeToString(sum[:])[:12]

	assert.Equal(t, want, FindingID(f))
	assert.Len(t, FindingID(f), 12)

	// Severity, source and suggestion do not affect identity; path/line/message do.
	g := f
	g.Severity, g.Source, g.Suggestion = domain.SeverityInfo, "llm", "x"
	assert.Equal(t, FindingID(f), FindingID(g))
	g.Line = 43
	assert.NotEqual(t, FindingID(f), FindingID(g))
}

func TestMarkersRoundTrip(t *testing.T) {
	assert.Equal(t, "<!-- ai-reviewer:id=0123456789ab -->", IDMarker("0123456789ab"))
	body := "text\n" + IDMarker("0123456789ab") + "\n" + IDMarker("ba9876543210")
	assert.Equal(t, []string{"0123456789ab", "ba9876543210"}, ExtractIDs(body))
	assert.Empty(t, ExtractIDs("<!-- ai-reviewer:id=short -->"))

	ids := ExistingIDs([]domain.ExistingComment{{Body: body}, {Body: "no marker"}})
	assert.Equal(t, map[string]struct{}{"0123456789ab": {}, "ba9876543210": {}}, ids)
}

func TestSummaryMarker(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef01234567"
	body := SummaryMarker(sha) + "\n## AI review"
	assert.Equal(t, "<!-- ai-reviewer:summary sha="+sha+" -->", SummaryMarker(sha))
	assert.True(t, IsSummary(body))
	got, ok := SummarySHA(body)
	assert.True(t, ok)
	assert.Equal(t, sha, got)

	noSHA := SummaryMarker("") + "\nbody"
	assert.True(t, IsSummary(noSHA))
	_, ok = SummarySHA(noSHA)
	assert.False(t, ok)

	// A marker that is not at the start (e.g. quoted by a human) does not count.
	quoted := "> " + SummaryMarker(sha)
	assert.False(t, IsSummary(quoted))
	_, ok = SummarySHA(quoted)
	assert.False(t, ok)
	assert.False(t, IsSummary("<!-- ai-reviewer:summary sha=NOTHEX -->"))
}
