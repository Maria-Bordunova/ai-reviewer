package diff

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const multi = `diff --git a/a.go b/a.go
index 1111111..2222222 100644
--- a/a.go
+++ b/a.go
@@ -1,2 +1,3 @@
 package a
+var x = 1
 func f() {}
diff --git a/new.go b/new.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/new.go
@@ -0,0 +1 @@
+package a
diff --git a/old.go b/old.go
deleted file mode 100644
index 4444444..0000000
--- a/old.go
+++ /dev/null
@@ -1 +0,0 @@
-package a
diff --git a/x.go b/y.go
similarity index 100%
rename from x.go
rename to y.go
`

func TestSplitPatch(t *testing.T) {
	got, err := SplitPatch(multi)
	require.NoError(t, err)
	require.Len(t, got, 4)

	assert.Equal(t, FilePatch{Path: "a.go", Patch: "@@ -1,2 +1,3 @@\n package a\n+var x = 1\n func f() {}\n"}, got[0])
	assert.Equal(t, FilePatch{Path: "new.go", Added: true, Patch: "@@ -0,0 +1,1 @@\n+package a\n"}, got[1]) // header normalized by go-gitdiff
	assert.Equal(t, "old.go", got[2].Path)
	assert.True(t, got[2].Deleted)
	assert.Equal(t, FilePatch{Path: "y.go", PreviousPath: "x.go"}, got[3])

	// The per-file patch round-trips through Parse.
	f, err := Parse(got[0].Path, got[0].Patch)
	require.NoError(t, err)
	assert.Equal(t, []int{2}, f.AddedLines())

	_, err = SplitPatch("diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1,1 +1,1 @@\n garbage")
	require.Error(t, err)
}
