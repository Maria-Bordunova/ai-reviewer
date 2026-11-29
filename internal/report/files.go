package report

import (
	"errors"
	"fmt"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/glob"
)

// SkipReason explains why a file was not reviewed.
type SkipReason string

// Skip reasons. Limit reasons make the review partial.
const (
	SkipExcluded   SkipReason = "excluded"
	SkipRemoved    SkipReason = "removed"
	SkipNoPatch    SkipReason = "no textual patch (binary, too large for the API or rename only)"
	SkipBinary     SkipReason = "binary"
	SkipBadPatch   SkipReason = "unparsable patch"
	SkipNoAdded    SkipReason = "no added lines"
	SkipPatchLimit SkipReason = "patch exceeds max_patch_bytes"
	SkipFilesLimit SkipReason = "exceeds max_files"
)

// IsLimit reports whether the reason is a limit (the review is then partial).
func (r SkipReason) IsLimit() bool {
	return r == SkipPatchLimit || r == SkipFilesLimit
}

// SkippedFile is a file left out of the review.
type SkippedFile struct {
	Path   string
	Reason SkipReason
}

// ReviewFile is a file selected for review with its parsed patch.
type ReviewFile struct {
	domain.ChangedFile
	Diff *diff.File
}

// FileLimits configures file selection.
type FileLimits struct {
	Exclude       []string // globs (built-in + user)
	MaxFiles      int      // 0 = unlimited
	MaxPatchBytes int      // 0 = unlimited
}

// FileSelection is the result of SelectFiles.
type FileSelection struct {
	Files   []ReviewFile
	Skipped []SkippedFile
}

// Partial reports whether some files were skipped because of limits.
func (s FileSelection) Partial() bool {
	for _, sk := range s.Skipped {
		if sk.Reason.IsLimit() {
			return true
		}
	}
	return false
}

// Diffs returns parsed patches indexed by path.
func (s FileSelection) Diffs() map[string]*diff.File {
	m := make(map[string]*diff.File, len(s.Files))
	for _, f := range s.Files {
		m[f.Path] = f.Diff
	}
	return m
}

// SelectFiles filters PR files in order: exclude globs → removed → empty/binary/
// unparsable patch → no added lines → max_patch_bytes → max_files (in API order).
// Files without added lines are skipped because there is nothing to comment on.
func SelectFiles(files []domain.ChangedFile, lim FileLimits) FileSelection {
	var sel FileSelection
	skip := func(p string, r SkipReason) { sel.Skipped = append(sel.Skipped, SkippedFile{Path: p, Reason: r}) }

	for _, f := range files {
		switch {
		case glob.MatchAny(lim.Exclude, f.Path):
			skip(f.Path, SkipExcluded)
			continue
		case f.Status == domain.FileRemoved:
			skip(f.Path, SkipRemoved)
			continue
		case lim.MaxPatchBytes > 0 && len(f.Patch) > lim.MaxPatchBytes:
			skip(f.Path, SkipPatchLimit)
			continue
		}

		d, err := diff.Parse(f.Path, f.Patch)
		switch {
		case errors.Is(err, diff.ErrEmptyPatch):
			skip(f.Path, SkipNoPatch)
			continue
		case err != nil:
			skip(f.Path, SkipBadPatch)
			continue
		case d.Binary:
			skip(f.Path, SkipBinary)
			continue
		case len(d.AddedLines()) == 0:
			skip(f.Path, SkipNoAdded)
			continue
		}

		if lim.MaxFiles > 0 && len(sel.Files) >= lim.MaxFiles {
			skip(f.Path, SkipFilesLimit)
			continue
		}
		sel.Files = append(sel.Files, ReviewFile{ChangedFile: f, Diff: d})
	}
	return sel
}

// String implements fmt.Stringer for logs.
func (s SkippedFile) String() string { return fmt.Sprintf("%s (%s)", s.Path, s.Reason) }
