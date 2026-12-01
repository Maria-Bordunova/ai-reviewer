package diff

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "diff", name))
	require.NoError(t, err)
	return string(b)
}

func TestParse_Fixtures(t *testing.T) {
	tests := []struct {
		fixture   string
		wantAdded []int
		wantHunks int
		binary    bool
	}{
		{"added.patch", []int{1, 2, 3}, 1, false},
		{"deleted.patch", []int{}, 1, false},
		{"modified.patch", []int{3}, 1, false},
		{"multi_hunk.patch", []int{5, 6, 22}, 2, false},
		{"renamed.patch", []int{6}, 1, false},
		{"no_trailing_newline.patch", []int{1}, 1, false},
		{"no_eol_marker.patch", []int{1}, 1, false},
		{"binary_git.patch", []int{}, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			f, err := Parse("pkg/file.go", fixture(t, tt.fixture))
			require.NoError(t, err)
			assert.Equal(t, "pkg/file.go", f.Path)
			assert.Equal(t, tt.binary, f.Binary)
			assert.Len(t, f.Hunks, tt.wantHunks)
			assert.Equal(t, tt.wantAdded, f.AddedLines())
			for _, n := range tt.wantAdded {
				assert.True(t, f.IsAdded(n), "line %d", n)
			}
		})
	}
}

func TestParse_LineNumbers(t *testing.T) {
	f, err := Parse("a.go", fixture(t, "multi_hunk.patch"))
	require.NoError(t, err)

	first := f.Hunks[0]
	assert.Equal(t, "@@ -2,6 +2,7 @@ import (", first.Header)
	assert.Equal(t, Line{Op: OpContext, OldLine: 2, NewLine: 2, Text: "\t\"fmt\""}, first.Lines[0])
	assert.Equal(t, Line{Op: OpDelete, OldLine: 5, Text: "func A() {}"}, first.Lines[3])
	assert.Equal(t, Line{Op: OpAdd, NewLine: 5, Text: "func A() { fmt.Println() }"}, first.Lines[4])
	assert.Equal(t, Line{Op: OpContext, OldLine: 7, NewLine: 8, Text: "func B() {}"}, first.Lines[7])

	second := f.Hunks[1]
	assert.Equal(t, Line{Op: OpAdd, NewLine: 22, Text: "\ty := 2"}, second.Lines[1])
	assert.Equal(t, Line{Op: OpContext, OldLine: 22, NewLine: 24, Text: "}"}, second.Lines[3])

	// Context lines are not "changed".
	assert.False(t, f.IsAdded(2))
	assert.False(t, f.IsAdded(21))
	assert.False(t, f.IsAdded(100))
}

func TestParse_Errors(t *testing.T) {
	_, err := Parse("a.go", "")
	require.ErrorIs(t, err, ErrEmptyPatch)
	_, err = Parse("a.go", " \n")
	require.ErrorIs(t, err, ErrEmptyPatch)

	_, err = Parse("a.go", fixture(t, "garbage.patch"))
	require.Error(t, err)

	// Hunk header claims more lines than present.
	_, err = Parse("a.go", "@@ -1,3 +1,3 @@\n-a\n+b\n")
	require.Error(t, err)
}

func TestParse_FullGitPatch(t *testing.T) {
	patch := "diff --git a/x.go b/x.go\nindex 1..2 100644\n--- a/x.go\n+++ b/x.go\n" + fixture(t, "modified.patch")
	f, err := Parse("x.go", patch)
	require.NoError(t, err)
	assert.Equal(t, []int{3}, f.AddedLines())
}

func TestNumbered(t *testing.T) {
	f, err := Parse("svc.go", fixture(t, "modified.patch"))
	require.NoError(t, err)
	want := "@@ -1,4 +1,4 @@\n" +
		"1   | package svc\n" +
		"2   | \n" +
		"  - | func Run() error { return nil }\n" +
		"3 + | func Run(ctx context.Context) error { return nil }\n" +
		"4   | \n"
	assert.Equal(t, want, f.Numbered())
}

func TestNumbered_AlignsWidth(t *testing.T) {
	f, err := Parse("a.go", fixture(t, "multi_hunk.patch"))
	require.NoError(t, err)
	out := f.Numbered()
	assert.Contains(t, out, " 5 + | func A() { fmt.Println() }\n")
	assert.Contains(t, out, "   - | func A() {}\n")
	assert.Contains(t, out, "22 + | \ty := 2\n")
	assert.Contains(t, out, "@@ -20,3 +21,4 @@ func C() {\n")
}

func TestIntersectAdded(t *testing.T) {
	inc, err := Parse("a.go", "@@ -1,2 +1,5 @@\n one\n+two\n+three\n four\n+five\n")
	require.NoError(t, err)
	full, err := Parse("a.go", "@@ -0,0 +1,2 @@\n+one\n+two\n")
	require.NoError(t, err)

	got := inc.IntersectAdded(full)
	assert.Equal(t, []int{2}, got.AddedLines())
	assert.Equal(t, inc.Hunks, got.Hunks)
	assert.Equal(t, []int{2, 3, 5}, inc.AddedLines(), "receiver is not modified")
	assert.Empty(t, inc.IntersectAdded(nil).AddedLines())
}
