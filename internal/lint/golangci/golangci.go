// Package golangci implements the review.Linter port by running golangci-lint
// (v2, external binary) in the checked-out repository and parsing its JSON output.
//
// Only issues introduced since the PR base are reported (--new-from-rev), and only
// packages that contain changed .go files are analyzed. A missing binary or a PR
// without Go files yields an empty result and a log warning, not an error.
package golangci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/review"
)

// Options configures the linter adapter.
type Options struct {
	WorkDir string        // repository checkout root; default "."
	Binary  string        // default "golangci-lint" (looked up in PATH)
	Timeout time.Duration // whole run; default 5m
	Logger  *slog.Logger
}

// Runner executes a command in dir and returns stdout, stderr and the exit code.
// err is non-nil only if the command could not be run or was killed.
type Runner func(ctx context.Context, dir, name string, args ...string) (stdout, stderr []byte, exitCode int, err error)

// Linter implements review.Linter.
type Linter struct {
	opts     Options
	run      Runner
	lookPath func(string) (string, error)
}

var _ review.Linter = (*Linter)(nil)

// New creates the adapter that executes real processes.
func New(opts Options) *Linter {
	return newWith(opts, execRunner, exec.LookPath)
}

func newWith(opts Options, run Runner, lookPath func(string) (string, error)) *Linter {
	if opts.WorkDir == "" {
		opts.WorkDir = "."
	}
	if opts.Binary == "" {
		opts.Binary = "golangci-lint"
	}
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Minute
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	return &Linter{opts: opts, run: run, lookPath: lookPath}
}

// Run lints the packages touched by the PR and returns issues introduced since pr.BaseSHA.
func (l *Linter) Run(ctx context.Context, pr domain.PullRequest) ([]domain.Finding, error) {
	pkgs := changedPackages(pr.Files)
	if len(pkgs) == 0 {
		l.opts.Logger.InfoContext(ctx, "golangci-lint skipped: no Go files changed")
		return nil, nil
	}
	bin, err := l.lookPath(l.opts.Binary)
	if err != nil {
		l.opts.Logger.WarnContext(ctx, "golangci-lint skipped: binary not found", "binary", l.opts.Binary, "error", err)
		return nil, nil
	}
	if pr.BaseSHA == "" {
		return nil, errors.New("golangci-lint: base SHA is empty")
	}

	ctx, cancel := context.WithTimeout(ctx, l.opts.Timeout)
	defer cancel()

	// A shallow checkout lacks the base commit and --new-from-rev would fail obscurely.
	if _, stderr, code, err := l.run(ctx, l.opts.WorkDir, "git", "cat-file", "-e", pr.BaseSHA+"^{commit}"); err != nil || code != 0 {
		return nil, fmt.Errorf("golangci-lint: base commit %s is not in the checkout (use actions/checkout with fetch-depth: 0): %s",
			short(pr.BaseSHA), tail(stderr, err))
	}

	args := append([]string{
		"run",
		"--output.json.path=stdout",
		"--show-stats=false",
		"--issues-exit-code=0",
		"--max-issues-per-linter=0",
		"--max-same-issues=0",
		"--new-from-rev=" + pr.BaseSHA,
	}, pkgs...)

	start := time.Now()
	stdout, stderr, code, err := l.run(ctx, l.opts.WorkDir, bin, args...)
	if err != nil {
		return nil, fmt.Errorf("golangci-lint: run: %w (%s)", err, tail(stderr, nil))
	}
	if code != 0 {
		return nil, fmt.Errorf("golangci-lint: exit code %d: %s", code, tail(stderr, nil))
	}
	findings, err := Parse(stdout, l.opts.WorkDir)
	if err != nil {
		return nil, err
	}
	l.opts.Logger.InfoContext(ctx, "golangci-lint finished",
		"packages", len(pkgs), "findings", len(findings), "duration", time.Since(start).String())
	return findings, nil
}

// changedPackages returns "./dir" patterns of directories with added or modified .go files.
func changedPackages(files []domain.ChangedFile) []string {
	set := map[string]struct{}{}
	for _, f := range files {
		if f.Status == domain.FileRemoved || !strings.HasSuffix(f.Path, ".go") {
			continue
		}
		set["./"+path.Dir(f.Path)] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, strings.TrimSuffix(p, "/."))
	}
	slices.Sort(out)
	return out
}

// report mirrors the subset of golangci-lint v2 JSON output that is used.
type report struct {
	Issues []issue `json:"Issues"`
}

type issue struct {
	FromLinter string `json:"FromLinter"`
	Text       string `json:"Text"`
	Severity   string `json:"Severity"`
	Pos        struct {
		Filename string `json:"Filename"`
		Line     int    `json:"Line"`
	} `json:"Pos"`
}

// typecheck issues carry the real compiler positions inside Text, e.g.
// ": # example.com/pkg\npkg/a.go:11:6: declared and not used: x".
var compilerPosRe = regexp.MustCompile(`(?m)^(\S+\.go):(\d+):(?:\d+:)? (.+)$`)

// Parse converts golangci-lint JSON output into findings. Paths are made relative
// to workDir and slash-separated, to match PR file paths.
func Parse(data []byte, workDir string) ([]domain.Finding, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var r report
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("golangci-lint: parse json output: %w", err)
	}
	var out []domain.Finding
	for _, is := range r.Issues {
		if is.FromLinter == "typecheck" {
			if ms := compilerPosRe.FindAllStringSubmatch(is.Text, -1); len(ms) > 0 {
				for _, m := range ms {
					line, _ := strconv.Atoi(m[2])
					out = append(out, finding(is, relPath(m[1], workDir), line, m[3]))
				}
				continue
			}
		}
		out = append(out, finding(is, relPath(is.Pos.Filename, workDir), is.Pos.Line, is.Text))
	}
	return out, nil
}

func finding(is issue, p string, line int, text string) domain.Finding {
	return domain.Finding{
		Source:   domain.SourceGolangci,
		Path:     p,
		Line:     line,
		Severity: severity(is.Severity, is.FromLinter),
		Category: category(is.FromLinter),
		Message:  strings.TrimSpace(text) + " (" + is.FromLinter + ")",
	}
}

// severity maps the severity set by the repo's golangci-lint config (severity.rules);
// without one, compile errors are errors and everything else is a warning.
func severity(s, linter string) domain.Severity {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error", "critical", "high", "blocker":
		return domain.SeverityError
	case "warning", "warn", "medium", "major":
		return domain.SeverityWarning
	case "info", "low", "minor", "note", "notice":
		return domain.SeverityInfo
	}
	if linter == "typecheck" {
		return domain.SeverityError
	}
	return domain.SeverityWarning
}

var categories = map[string]string{
	"gosec": "security",

	"typecheck": "bug", "govet": "bug", "errcheck": "bug", "staticcheck": "bug", "errorlint": "bug",
	"bodyclose": "bug", "contextcheck": "bug", "nilerr": "bug", "nilnil": "bug", "rowserrcheck": "bug",
	"sqlclosecheck": "bug", "noctx": "bug", "copyloopvar": "bug", "durationcheck": "bug", "makezero": "bug",

	"prealloc": "performance", "perfsprint": "performance",

	"thelper": "tests", "tparallel": "tests", "testifylint": "tests", "paralleltest": "tests",

	"revive": "style", "gofmt": "style", "goimports": "style", "gofumpt": "style", "gci": "style",
	"misspell": "style", "whitespace": "style", "godot": "style", "stylecheck": "style", "lll": "style",
}

func category(linter string) string {
	if c, ok := categories[linter]; ok {
		return c
	}
	return "maintainability"
}

func relPath(p, workDir string) string {
	if filepath.IsAbs(p) {
		if abs, err := filepath.Abs(workDir); err == nil {
			if rel, err := filepath.Rel(abs, p); err == nil {
				p = rel
			}
		}
	}
	return strings.TrimPrefix(filepath.ToSlash(p), "./")
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// tail returns the last part of stderr for error messages.
func tail(stderr []byte, err error) string {
	s := strings.TrimSpace(string(stderr))
	if s == "" && err != nil {
		s = err.Error()
	}
	const limit = 1000
	if len(s) > limit {
		s = "…" + s[len(s)-limit:]
	}
	return s
}

func execRunner(ctx context.Context, dir, name string, args ...string) ([]byte, []byte, int, error) {
	// name/args are built by this package (binary from LookPath, fixed flags, SHA, package dirs); no shell is involved.
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: see above
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && ctx.Err() == nil {
		return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), nil
	}
	if err != nil {
		return stdout.Bytes(), stderr.Bytes(), -1, err
	}
	return stdout.Bytes(), stderr.Bytes(), 0, nil
}
