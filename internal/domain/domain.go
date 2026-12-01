// Package domain holds the VCS-agnostic data types shared by the review core
// and its adapters. It is a leaf package: it imports nothing from this module,
// so review, report, config and adapters can all depend on it without cycles.
package domain

import (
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

// Finding sources.
const (
	SourceGolangci = "golangci"
	SourceLLM      = "llm"
)

// Finding is a single review remark attached to a line of the new file version.
type Finding struct {
	Source     string // SourceGolangci | SourceLLM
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
	FileAdded     FileStatus = "added"
	FileModified  FileStatus = "modified"
	FileRemoved   FileStatus = "removed"
	FileRenamed   FileStatus = "renamed"
	FileCopied    FileStatus = "copied"
	FileChanged   FileStatus = "changed"
	FileUnchanged FileStatus = "unchanged"
)

// ChangedFile is a file touched by a pull request together with its patch.
type ChangedFile struct {
	Path         string
	PreviousPath string // set for renames
	Status       FileStatus
	Patch        string // unified diff hunk(s) without file headers; empty for binary or too large files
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
	// Warnings describe partial failures (e.g. a batch dropped after an invalid
	// answer); they are shown in the review summary.
	Warnings []string
}

// Tool describes a context tool that may be exposed to the LLM (agentic mode, ADR-0002).
type Tool struct {
	Name        string
	Description string
}

// Comparison statuses of two commits (GitHub compare API).
const (
	CompareAhead     = "ahead"     // head contains base: a linear continuation
	CompareIdentical = "identical" // nothing changed
	CompareBehind    = "behind"
	CompareDiverged  = "diverged" // e.g. after a force push or rebase
)

// Comparison is the diff between two commits of the repository.
type Comparison struct {
	Status string // Compare* constants
	Files  []ChangedFile
}
