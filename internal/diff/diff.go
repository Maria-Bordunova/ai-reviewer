// Package diff parses unified diff patches and maps changed lines of the new file version.
//
// GitHub returns per-file patches without file headers (only "@@" hunks), so Parse
// prepends a synthetic header before handing the patch to go-gitdiff. Full git
// patches (with "diff --git" headers) are accepted as well.
package diff

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

// Op is the kind of a patch line.
type Op int

// Line kinds.
const (
	OpContext Op = iota
	OpDelete
	OpAdd
)

// Line is a single line of a hunk.
type Line struct {
	Op      Op
	OldLine int    // 0 for added lines
	NewLine int    // 0 for deleted lines
	Text    string // without the trailing newline
}

// Hunk is one "@@" fragment of a patch.
type Hunk struct {
	Header string // "@@ -a,b +c,d @@ section"
	Lines  []Line
}

// File is a parsed patch of a single file.
type File struct {
	Path   string
	Binary bool
	Hunks  []Hunk

	added map[int]struct{}
}

// ErrEmptyPatch is returned for an empty patch (binary file, too large for the API, or pure rename/mode change).
var ErrEmptyPatch = errors.New("empty patch")

// Parse parses the patch of the file at path.
func Parse(path, patch string) (*File, error) {
	if strings.TrimSpace(patch) == "" {
		return nil, ErrEmptyPatch
	}
	src := patch
	if !strings.HasPrefix(src, "diff --git ") && !strings.HasPrefix(src, "--- ") {
		src = "--- a/" + path + "\n+++ b/" + path + "\n" + src
	}
	if !strings.HasSuffix(src, "\n") {
		src += "\n"
	}

	files, _, err := gitdiff.Parse(strings.NewReader(src))
	if err != nil {
		return nil, fmt.Errorf("parse patch %s: %w", path, err)
	}
	if len(files) != 1 {
		return nil, fmt.Errorf("parse patch %s: expected 1 file, got %d", path, len(files))
	}
	gf := files[0]

	f := &File{Path: path, Binary: gf.IsBinary, added: map[int]struct{}{}}
	for _, frag := range gf.TextFragments {
		f.Hunks = append(f.Hunks, convertFragment(frag, f.added))
	}
	if !f.Binary && len(f.Hunks) == 0 {
		return nil, fmt.Errorf("parse patch %s: no hunks found", path)
	}
	return f, nil
}

func convertFragment(frag *gitdiff.TextFragment, added map[int]struct{}) Hunk {
	h := Hunk{Header: strings.TrimRight(frag.Header(), "\n"), Lines: make([]Line, 0, len(frag.Lines))}
	oldN, newN := int(frag.OldPosition), int(frag.NewPosition)
	for _, l := range frag.Lines {
		line := Line{Text: strings.TrimSuffix(l.Line, "\n")}
		switch l.Op {
		case gitdiff.OpAdd:
			line.Op, line.NewLine = OpAdd, newN
			added[newN] = struct{}{}
			newN++
		case gitdiff.OpDelete:
			line.Op, line.OldLine = OpDelete, oldN
			oldN++
		default:
			line.Op, line.OldLine, line.NewLine = OpContext, oldN, newN
			oldN++
			newN++
		}
		h.Lines = append(h.Lines, line)
	}
	return h
}

// IsAdded reports whether line (in the new version) was added or modified by the patch.
func (f *File) IsAdded(line int) bool {
	_, ok := f.added[line]
	return ok
}

// IntersectAdded returns a copy of f whose added lines are only those also added
// in other (nil other: none). Hunks are kept as is. It is used for incremental
// reviews: a line may be commented on only if it is new since the previously
// reviewed commit and also part of the pull request diff (GitHub rejects
// comments outside the PR diff).
func (f *File) IntersectAdded(other *File) *File {
	out := &File{Path: f.Path, Binary: f.Binary, Hunks: f.Hunks, added: map[int]struct{}{}}
	if other == nil {
		return out
	}
	for n := range f.added {
		if other.IsAdded(n) {
			out.added[n] = struct{}{}
		}
	}
	return out
}

// AddedLines returns added/modified line numbers of the new version in ascending order.
func (f *File) AddedLines() []int {
	out := make([]int, 0, len(f.added))
	for n := range f.added {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Numbered renders the patch for the LLM prompt: every line is prefixed with its
// number in the new version, so the model can reference lines exactly. Deleted
// lines have no new number and are shown only as context.
//
//	@@ -10,2 +10,3 @@ func f
//	  10   | unchanged
//	     - | removed
//	  11 + | added
func (f *File) Numbered() string {
	width := 1
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			width = max(width, len(strconv.Itoa(l.NewLine)))
		}
	}
	var b strings.Builder
	for _, h := range f.Hunks {
		b.WriteString(h.Header)
		b.WriteByte('\n')
		for _, l := range h.Lines {
			num := ""
			if l.NewLine > 0 {
				num = strconv.Itoa(l.NewLine)
			}
			mark := " "
			switch l.Op {
			case OpAdd:
				mark = "+"
			case OpDelete:
				mark = "-"
			}
			fmt.Fprintf(&b, "%*s %s | %s\n", width, num, mark, l.Text)
		}
	}
	return b.String()
}

// FilePatch is one file of a multi-file unified diff (e.g. `git diff` output),
// with Patch in the GitHub API form: hunks only, without file headers.
type FilePatch struct {
	Path, PreviousPath string
	Added, Deleted     bool
	Binary             bool
	Patch              string
}

// SplitPatch parses a multi-file unified diff into per-file patches. It is used
// for local runs, where the diff comes from `git diff` instead of the GitHub API.
func SplitPatch(text string) ([]FilePatch, error) {
	files, _, err := gitdiff.Parse(strings.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("diff: parse: %w", err)
	}
	out := make([]FilePatch, 0, len(files))
	for _, f := range files {
		fp := FilePatch{
			Path:    f.NewName,
			Added:   f.IsNew,
			Deleted: f.IsDelete,
			Binary:  f.IsBinary,
		}
		if f.IsDelete {
			fp.Path = f.OldName
		}
		if f.IsRename || f.IsCopy {
			fp.PreviousPath = f.OldName
		}
		var b strings.Builder
		for _, frag := range f.TextFragments {
			b.WriteString(frag.String())
		}
		fp.Patch = b.String()
		out = append(out, fp)
	}
	return out, nil
}
