// Package review orchestrates the review pipeline and declares its ports
// (interfaces implemented by adapters in other internal packages).
// Data types live in internal/domain.
package review

import (
	"context"
	"errors"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// VCS is the port to the code hosting platform.
type VCS interface {
	GetPullRequest(ctx context.Context, owner, repo string, n int) (domain.PullRequest, error)
	ListBotComments(ctx context.Context, pr domain.PullRequest) ([]domain.ExistingComment, error)
	// CreateReview returns an error wrapping ErrReviewRejected when the platform
	// refuses the review as invalid (e.g. a comment outside the diff).
	CreateReview(ctx context.Context, pr domain.PullRequest, body string, comments []domain.InlineComment) error
	UpsertSummary(ctx context.Context, pr domain.PullRequest, body string) error
	// CompareCommits returns the files changed between two commits (incremental
	// review on a new push). base may be unknown to the platform (force push).
	CompareCommits(ctx context.Context, pr domain.PullRequest, base, head string) (domain.Comparison, error)
}

// ErrReviewRejected marks a review refused by the platform as invalid (HTTP 422
// on GitHub). The orchestrator then publishes the findings in the summary instead.
var ErrReviewRejected = errors.New("review rejected by the platform")

// Linter is the port to the deterministic static-analysis layer.
type Linter interface {
	Run(ctx context.Context, pr domain.PullRequest) ([]domain.Finding, error)
}

// LLMReviewer is the port to the semantic (LLM) review layer.
type LLMReviewer interface {
	Review(ctx context.Context, in domain.LLMInput) (domain.LLMOutput, error)
}

// ContextProvider is the extension point for agentic mode (ADR-0002).
// In v1 it has no implementation and is always nil: the LLM gets no tools.
type ContextProvider interface {
	Tools(ctx context.Context) ([]domain.Tool, error)
}
