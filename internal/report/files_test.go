package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

func patch(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "diff", name))
	require.NoError(t, err)
	return string(b)
}

func paths(files []ReviewFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func skipped(s FileSelection) map[string]SkipReason {
	out := map[string]SkipReason{}
	for _, sk := range s.Skipped {
		out[sk.Path] = sk.Reason
	}
	return out
}

func TestSelectFiles(t *testing.T) {
	added := domain.ChangedFile{Path: "cmd/main.go", Status: domain.FileAdded, Patch: patch(t, "added.patch")}
	modified := domain.ChangedFile{Path: "svc/run.go", Status: domain.FileModified, Patch: patch(t, "modified.patch")}
	multi := domain.ChangedFile{Path: "svc/multi.go", Status: domain.FileModified, Patch: patch(t, "multi_hunk.patch")}
	renamed := domain.ChangedFile{Path: "pkg/new.go", PreviousPath: "pkg/old.go", Status: domain.FileRenamed, Patch: patch(t, "renamed.patch")}
	renameOnly := domain.ChangedFile{Path: "pkg/moved.go", PreviousPath: "pkg/orig.go", Status: domain.FileRenamed}
	removed := domain.ChangedFile{Path: "old/gone.go", Status: domain.FileRemoved, Patch: patch(t, "deleted.patch")}
	binaryAPI := domain.ChangedFile{Path: "assets/logo.png", Status: domain.FileModified} // GitHub omits patch
	binaryGit := domain.ChangedFile{Path: "assets/icon.png", Status: domain.FileModified, Patch: patch(t, "binary_git.patch")}
	garbage := domain.ChangedFile{Path: "weird.go", Status: domain.FileModified, Patch: patch(t, "garbage.patch")}
	onlyDeletes := domain.ChangedFile{Path: "svc/trim.go", Status: domain.FileModified, Patch: "@@ -1,2 +1,1 @@\n a\n-b\n"}
	vendored := domain.ChangedFile{Path: "vendor/lib/x.go", Status: domain.FileModified, Patch: patch(t, "modified.patch")}
	generated := domain.ChangedFile{Path: "api/v1/x.pb.go", Status: domain.FileAdded, Patch: patch(t, "added.patch")}
	mock := domain.ChangedFile{Path: "internal/mocks/m.go", Status: domain.FileAdded, Patch: patch(t, "added.patch")}
	huge := domain.ChangedFile{Path: "big.go", Status: domain.FileAdded, Patch: "@@ -0,0 +1,1 @@\n+" + strings.Repeat("x", 200) + "\n"}

	exclude := append(append([]string{}, config.BuiltinExclude...), "**/mocks/**")

	tests := []struct {
		name        string
		files       []domain.ChangedFile
		limits      FileLimits
		wantFiles   []string
		wantSkipped map[string]SkipReason
		partial     bool
	}{
		{
			name:      "added, modified, multi-hunk and renamed are reviewed",
			files:     []domain.ChangedFile{added, modified, multi, renamed},
			limits:    FileLimits{Exclude: exclude},
			wantFiles: []string{"cmd/main.go", "svc/run.go", "svc/multi.go", "pkg/new.go"},
		},
		{
			name:      "nothing to review",
			files:     []domain.ChangedFile{removed, renameOnly, binaryAPI, binaryGit, garbage, onlyDeletes},
			limits:    FileLimits{Exclude: exclude},
			wantFiles: []string{},
			wantSkipped: map[string]SkipReason{
				"old/gone.go":     SkipRemoved,
				"pkg/moved.go":    SkipNoPatch,
				"assets/logo.png": SkipNoPatch,
				"assets/icon.png": SkipBinary,
				"weird.go":        SkipBadPatch,
				"svc/trim.go":     SkipNoAdded,
			},
		},
		{
			name:        "built-in and user exclusions",
			files:       []domain.ChangedFile{vendored, generated, mock, added},
			limits:      FileLimits{Exclude: exclude},
			wantFiles:   []string{"cmd/main.go"},
			wantSkipped: map[string]SkipReason{"vendor/lib/x.go": SkipExcluded, "api/v1/x.pb.go": SkipExcluded, "internal/mocks/m.go": SkipExcluded},
		},
		{
			name:        "max_patch_bytes",
			files:       []domain.ChangedFile{huge, added},
			limits:      FileLimits{MaxPatchBytes: 100},
			wantFiles:   []string{"cmd/main.go"},
			wantSkipped: map[string]SkipReason{"big.go": SkipPatchLimit},
			partial:     true,
		},
		{
			name:        "max_files keeps API order and counts only reviewable files",
			files:       []domain.ChangedFile{removed, added, modified, multi},
			limits:      FileLimits{MaxFiles: 2},
			wantFiles:   []string{"cmd/main.go", "svc/run.go"},
			wantSkipped: map[string]SkipReason{"old/gone.go": SkipRemoved, "svc/multi.go": SkipFilesLimit},
			partial:     true,
		},
		{
			name:      "zero limits mean unlimited",
			files:     []domain.ChangedFile{huge, added, modified},
			limits:    FileLimits{},
			wantFiles: []string{"big.go", "cmd/main.go", "svc/run.go"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sel := SelectFiles(tt.files, tt.limits)
			assert.Equal(t, tt.wantFiles, paths(sel.Files))
			if tt.wantSkipped == nil {
				tt.wantSkipped = map[string]SkipReason{}
			}
			assert.Equal(t, tt.wantSkipped, skipped(sel))
			assert.Equal(t, tt.partial, sel.Partial())
			for _, f := range sel.Files {
				require.NotNil(t, f.Diff)
				assert.Same(t, f.Diff, sel.Diffs()[f.Path])
			}
		})
	}
}

func TestSkippedFileString(t *testing.T) {
	assert.Equal(t, "a.go (excluded)", SkippedFile{Path: "a.go", Reason: SkipExcluded}.String())
}
