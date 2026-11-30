package golangci

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

func readFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golangci", "output.json"))
	require.NoError(t, err)
	return b
}

func TestParse_Fixture(t *testing.T) {
	got, err := Parse(readFixture(t), ".")
	require.NoError(t, err)

	g := func(path string, line int, sev domain.Severity, cat, msg string) domain.Finding {
		return domain.Finding{Source: domain.SourceGolangci, Path: path, Line: line, Severity: sev, Category: cat, Message: msg}
	}
	assert.Equal(t, []domain.Finding{
		g("pkg/a.go", 13, domain.SeverityWarning, "bug", "Error return value of `os.Remove` is not checked (errcheck)"),
		g("cmd/tool/main.go", 21, domain.SeverityError, "security", "G304: Potential file inclusion via variable (gosec)"),
		g("pkg/a.go", 12, domain.SeverityInfo, "style", "exported: exported function New should have comment or be unexported (revive)"),
		g("pkg/a.go", 11, domain.SeverityError, "bug", "declared and not used: unused (typecheck)"),
		g("pkg/b.go", 3, domain.SeverityError, "bug", "\"fmt\" imported and not used (typecheck)"),
		g("pkg/c.go", 1, domain.SeverityError, "bug", "could not load package: unexpected layout (typecheck)"),
		g("pkg/a.go", 12, domain.SeverityWarning, "maintainability", "New - result 0 (error) is always nil (unparam)"),
	}, got)
}

func TestParse_EdgeCases(t *testing.T) {
	got, err := Parse(nil, ".")
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = Parse([]byte(`{"Issues":null,"Report":{}}`), ".")
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = Parse([]byte("level=error msg=boom"), ".")
	require.ErrorContains(t, err, "parse json output")

	// Absolute paths (--path-mode abs) are made relative to the workdir.
	wd := t.TempDir()
	abs := filepath.Join(wd, "pkg", "a.go")
	got, err = Parse([]byte(`{"Issues":[{"FromLinter":"errcheck","Text":"x","Pos":{"Filename":`+quote(abs)+`,"Line":2}}]}`), wd)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "pkg/a.go", got[0].Path)
}

func quote(s string) string { return `"` + filepath.ToSlash(s) + `"` }

func TestSeverityAndCategory(t *testing.T) {
	for in, want := range map[string]domain.Severity{
		"error": domain.SeverityError, "HIGH": domain.SeverityError,
		"warning": domain.SeverityWarning, "medium": domain.SeverityWarning,
		"info": domain.SeverityInfo, "low": domain.SeverityInfo,
		"": domain.SeverityWarning, "weird": domain.SeverityWarning,
	} {
		assert.Equal(t, want, severity(in, "errcheck"), in)
	}
	assert.Equal(t, domain.SeverityError, severity("", "typecheck"))
	assert.Equal(t, domain.SeverityInfo, severity("info", "typecheck"), "explicit config wins")
	assert.Equal(t, "maintainability", category("gocyclo"))
}

func TestChangedPackages(t *testing.T) {
	files := []domain.ChangedFile{
		{Path: "main.go", Status: domain.FileModified},
		{Path: "pkg/a.go", Status: domain.FileAdded},
		{Path: "pkg/a_test.go", Status: domain.FileModified},
		{Path: "pkg/sub/b.go", Status: domain.FileRenamed},
		{Path: "old/gone.go", Status: domain.FileRemoved},
		{Path: "README.md", Status: domain.FileModified},
	}
	assert.Equal(t, []string{".", "./pkg", "./pkg/sub"}, changedPackages(files))
	assert.Empty(t, changedPackages([]domain.ChangedFile{{Path: "docs/x.md"}}))
}

// call is a command observed by the fake runner.
type call struct {
	dir, name string
	args      []string
}

type fakeRunner struct {
	calls   []call
	respond func(c call) ([]byte, []byte, int, error)
}

func (f *fakeRunner) run(_ context.Context, dir, name string, args ...string) ([]byte, []byte, int, error) {
	c := call{dir, name, args}
	f.calls = append(f.calls, c)
	return f.respond(c)
}

func found(string) (string, error) { return "/usr/bin/golangci-lint", nil }

var goPR = domain.PullRequest{
	BaseSHA: "0123456789abcdef0123456789abcdef01234567",
	Files:   []domain.ChangedFile{{Path: "pkg/a.go", Status: domain.FileModified}},
}

func TestRun_CommandLineAndParsing(t *testing.T) {
	fx := readFixture(t)
	fr := &fakeRunner{respond: func(c call) ([]byte, []byte, int, error) {
		if c.name == "git" {
			return nil, nil, 0, nil
		}
		return fx, nil, 0, nil
	}}
	l := newWith(Options{WorkDir: "/repo"}, fr.run, found)

	got, err := l.Run(context.Background(), goPR)
	require.NoError(t, err)
	assert.Len(t, got, 7)

	require.Len(t, fr.calls, 2)
	assert.Equal(t, call{"/repo", "git", []string{"cat-file", "-e", goPR.BaseSHA + "^{commit}"}}, fr.calls[0])
	assert.Equal(t, call{"/repo", "/usr/bin/golangci-lint", []string{
		"run", "--output.json.path=stdout", "--show-stats=false", "--issues-exit-code=0",
		"--max-issues-per-linter=0", "--max-same-issues=0", "--new-from-rev=" + goPR.BaseSHA, "./pkg",
	}}, fr.calls[1])
}

func TestRun_SkipsWithoutError(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	fr := &fakeRunner{respond: func(call) ([]byte, []byte, int, error) { t.Fatal("must not run"); return nil, nil, 0, nil }}

	// No Go files.
	l := newWith(Options{Logger: log}, fr.run, found)
	got, err := l.Run(context.Background(), domain.PullRequest{BaseSHA: "abc", Files: []domain.ChangedFile{{Path: "README.md"}}})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Contains(t, logs.String(), "no Go files changed")

	// Binary missing.
	missing := func(string) (string, error) { return "", errors.New("executable file not found in $PATH") }
	l = newWith(Options{Logger: log}, fr.run, missing)
	got, err = l.Run(context.Background(), goPR)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Contains(t, logs.String(), "binary not found")
	assert.Contains(t, logs.String(), `"level":"WARN"`)
}

func TestRun_Errors(t *testing.T) {
	tests := []struct {
		name    string
		pr      domain.PullRequest
		respond func(c call) ([]byte, []byte, int, error)
		wantErr string
	}{
		{
			name:    "empty base",
			pr:      domain.PullRequest{Files: goPR.Files},
			wantErr: "base SHA is empty",
		},
		{
			name: "shallow checkout",
			pr:   goPR,
			respond: func(call) ([]byte, []byte, int, error) {
				return nil, []byte("fatal: Not a valid object name"), 128, nil
			},
			wantErr: "fetch-depth: 0",
		},
		{
			name: "linter failure exit code",
			pr:   goPR,
			respond: func(c call) ([]byte, []byte, int, error) {
				if c.name == "git" {
					return nil, nil, 0, nil
				}
				return nil, []byte("level=error msg=\"can't load config\""), 3, nil
			},
			wantErr: "exit code 3: level=error",
		},
		{
			name: "linter killed",
			pr:   goPR,
			respond: func(c call) ([]byte, []byte, int, error) {
				if c.name == "git" {
					return nil, nil, 0, nil
				}
				return nil, nil, -1, context.DeadlineExceeded
			},
			wantErr: "run: context deadline exceeded",
		},
		{
			name: "garbage output",
			pr:   goPR,
			respond: func(c call) ([]byte, []byte, int, error) {
				if c.name == "git" {
					return nil, nil, 0, nil
				}
				return []byte("not json"), nil, 0, nil
			},
			wantErr: "parse json output",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fr := &fakeRunner{respond: tt.respond}
			_, err := newWith(Options{}, fr.run, found).Run(context.Background(), tt.pr)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestTail(t *testing.T) {
	long := bytes.Repeat([]byte("x"), 1500)
	assert.Len(t, []rune(tail(long, nil)), 1001)
	assert.Equal(t, "boom", tail(nil, errors.New("boom")))
	assert.Equal(t, "msg", tail([]byte(" msg \n"), errors.New("ignored")))
}

func TestExecRunner(t *testing.T) {
	out, _, code, err := execRunner(context.Background(), t.TempDir(), "sh", "-c", "echo hi; exit 3")
	require.NoError(t, err)
	assert.Equal(t, 3, code)
	assert.Equal(t, "hi\n", string(out))

	_, _, _, err = execRunner(context.Background(), ".", "definitely-not-a-binary-xyz")
	require.Error(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, err = execRunner(ctx, ".", "sh", "-c", "sleep 5")
	require.Error(t, err)
}

func TestNewDefaults(t *testing.T) {
	l := New(Options{})
	assert.Equal(t, ".", l.opts.WorkDir)
	assert.Equal(t, "golangci-lint", l.opts.Binary)
	assert.NotZero(t, l.opts.Timeout)
}
