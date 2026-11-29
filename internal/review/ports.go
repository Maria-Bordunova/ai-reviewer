// Package review orchestrates the review pipeline and declares its ports
// (interfaces implemented by adapters in other internal packages).
package review

import (
	"context"
	"fmt"
	"strings"
)

// Severity of a finding. Ordering is meaningful: Info < Warning < Error.
// The zero value is invalid on purpose, so an unset severity is caught by validation.
type Severity int

// Severity levels.
const (
	SeverityInfo Severity = iota + 1
	SeverityWarning
	SeverityError
)

var severityNames = map[Severity]string{
	SeverityInfo:    "info",
	SeverityWarning: "warning",
	SeverityError:   "error",
}

// String returns the lowercase name of the severity.
func (s Severity) String() string {
	if n, ok := severityNames[s]; ok {
		return n
	}
	return fmt.Sprintf("severity(%d)", int(s))
}

// Valid reports whether s is one of the known levels.
func (s Severity) Valid() bool {
	_, ok := severityNames[s]
	return ok
}

// ParseSeverity parses "info", "warning" or "error" (case-insensitive).
func ParseSeverity(v string) (Severity, error) {
	norm := strings.ToLower(strings.TrimSpace(v))
	for s, n := range severityNames {
		if n == norm {
			return s, nil
		}
	}
	return 0, fmt.Errorf("unknown severity %q (want info|warning|error)", v)
}

// MarshalText implements encoding.TextMarshaler.
func (s Severity) MarshalText() ([]byte, error) {
	if !s.Valid() {
		return nil, fmt.Errorf("invalid severity %d", int(s))
	}
	return []byte(s.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler (used by YAML and JSON decoding).
func (s *Severity) UnmarshalText(b []byte) error {
	v, err := ParseSeverity(string(b))
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// Finding is a single review remark attached to a line of the new file version.
type Finding struct {
	Source     string // "golangci" | "llm"
	Path       string
	Line       int // line in the new version of the file
	Severity   Severity
	Category   string // bug | security | performance | style | tests | maintainability
	Message    string
	Suggestion string // optional
}

// FileStatus is the change status of a file in a pull request.
type FileStatus string

// File statuses as reported by the GitHub API.
const (
	FileAdded    FileStatus = "added"
	FileModified FileStatus = "modified"
	FileRemoved  FileStatus = "removed"
	FileRenamed  FileStatus = "renamed"
	FileCopied   FileStatus = "copied"
	FileChanged  FileStatus = "changed"
)

// ChangedFile is a file touched by a pull request together with its patch.
type ChangedFile struct {
	Path         string
	PreviousPath string // set for renames
	Status       FileStatus
	Patch        string // unified diff hunk(s); empty for binary or too large files
	Additions    int
	Deletions    int
}

// PullRequest is the VCS-agnostic view of a pull request under review.
type PullRequest struct {
	Owner, Repo      string
	Number           int
	Title, Body      string
	BaseSHA, HeadSHA string
	Files            []ChangedFile
}

// ExistingComment is a comment previously left by the bot on the pull request.
type ExistingComment struct {
	ID   int64
	Path string
	Line int
	Body string
}

// InlineComment is a review comment to be attached to a changed line.
type InlineComment struct {
	Path string
	Line int // line in the new version (side RIGHT)
	Body string
}

// LLMInput is what the LLM reviewer receives for one batch of files.
type LLMInput struct {
	PR             PullRequest
	Files          []ChangedFile
	Rules          string
	Language       string
	LinterFindings []Finding
}

// LLMOutput is the validated structured answer of the LLM reviewer.
type LLMOutput struct {
	Summary      string
	Findings     []Finding
	InputTokens  int
	OutputTokens int
}

// Tool describes a context tool that may be exposed to the LLM (agentic mode, ADR-0002).
type Tool struct {
	Name        string
	Description string
}

// VCS is the port to the code hosting platform.
type VCS interface {
	GetPullRequest(ctx context.Context, owner, repo string, n int) (PullRequest, error)
	ListBotComments(ctx context.Context, pr PullRequest) ([]ExistingComment, error)
	CreateReview(ctx context.Context, pr PullRequest, body string, comments []InlineComment) error
	UpsertSummary(ctx context.Context, pr PullRequest, body string) error
}

// Linter is the port to the deterministic static-analysis layer.
type Linter interface {
	Run(ctx context.Context, pr PullRequest) ([]Finding, error)
}

// LLMReviewer is the port to the semantic (LLM) review layer.
type LLMReviewer interface {
	Review(ctx context.Context, in LLMInput) (LLMOutput, error)
}

// ContextProvider is the extension point for agentic mode (ADR-0002).
// In v1 it has no implementation and is always nil: the LLM gets no tools.
type ContextProvider interface {
	Tools(ctx context.Context) ([]Tool, error)
}
