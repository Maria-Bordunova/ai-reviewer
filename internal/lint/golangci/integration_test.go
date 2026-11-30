//go:build integration

package golangci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// TestIntegration_NewIssuesOnly runs the real golangci-lint on a tiny git repository:
// an unchecked error that exists in the base commit must not be reported, the one
// added by the "PR" commit must be.
func TestIntegration_NewIssuesOnly(t *testing.T) {
	for _, bin := range []string{"git", "go", "golangci-lint"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not found in PATH", bin)
		}
	}

	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}

	git("init", "-q", "-b", "main")
	write("go.mod", "module example.com/demo\n\ngo 1.24\n")
	write(".golangci.yml", "version: \"2\"\nlinters:\n  default: none\n  enable: [errcheck]\n")
	write("pkg/a.go", "package pkg\n\nimport \"os\"\n\nfunc Old() {\n\tos.Remove(\"old\")\n}\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	base := git("rev-parse", "HEAD")

	write("pkg/a.go", "package pkg\n\nimport \"os\"\n\nfunc Old() {\n\tos.Remove(\"old\")\n}\n\nfunc New() {\n\tos.Remove(\"new\")\n}\n")
	git("commit", "-q", "-am", "pr")

	l := New(Options{WorkDir: dir, Timeout: 3 * time.Minute})
	got, err := l.Run(context.Background(), domain.PullRequest{
		BaseSHA: base,
		Files:   []domain.ChangedFile{{Path: "pkg/a.go", Status: domain.FileModified}},
	})
	require.NoError(t, err)
	require.Len(t, got, 1, "%+v", got)
	assert.Equal(t, "pkg/a.go", got[0].Path)
	assert.Equal(t, 10, got[0].Line)
	assert.Equal(t, domain.SourceGolangci, got[0].Source)
	assert.Equal(t, "bug", got[0].Category)
	assert.Contains(t, got[0].Message, "(errcheck)")

	// Unknown base commit → clear error (shallow checkout).
	_, err = l.Run(context.Background(), domain.PullRequest{
		BaseSHA: "1111111111111111111111111111111111111111",
		Files:   []domain.ChangedFile{{Path: "pkg/a.go", Status: domain.FileModified}},
	})
	require.ErrorContains(t, err, "fetch-depth: 0")
}
