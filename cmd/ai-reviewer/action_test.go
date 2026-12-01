package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/report"
)

const (
	testToken  = "ghs_test-token-not-a-secret" //nolint:gosec // G101: fake token for the fake API
	testAPIKey = "test-api-key-not-a-secret"
	baseSHA    = "0000000000000000000000000000000000000001"
	headSHA    = "0000000000000000000000000000000000000002"
)

// fakeGitHub serves the endpoints used by one review run and records what was posted.
type fakeGitHub struct {
	*httptest.Server
	mu        sync.Mutex
	config    string // .github/ai-review.yml at the base commit; "" = absent
	reviews   []map[string]any
	summaries []string
	auth      []string
}

func newFakeGitHub(t *testing.T, config string) *fakeGitHub {
	t.Helper()
	text, err := os.ReadFile(smokeDiff)
	require.NoError(t, err)
	patches, err := diff.SplitPatch(string(text))
	require.NoError(t, err)

	f := &fakeGitHub{config: config}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /repos/o/r/contents/.github/ai-review.yml", func(w http.ResponseWriter, r *http.Request) {
		if f.config == "" || r.URL.Query().Get("ref") != baseSHA {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]any{"message": "Not Found"})
			return
		}
		writeJSON(w, map[string]any{"type": "file", "encoding": "base64",
			"content": base64.StdEncoding.EncodeToString([]byte(f.config))})
	})
	mux.HandleFunc("GET /repos/o/r/pulls/1", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"number": 1, "title": "Add user cache", "body": "Adds a cache.",
			"base": map[string]any{"sha": baseSHA}, "head": map[string]any{"sha": headSHA}})
	})
	mux.HandleFunc("GET /repos/o/r/pulls/1/files", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"filename": patches[0].Path, "status": "added", "patch": patches[0].Patch}})
	})
	mux.HandleFunc("GET /repos/o/r/pulls/1/comments", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []any{})
	})
	mux.HandleFunc("GET /repos/o/r/issues/1/comments", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []map[string]any
		for i, s := range f.summaries {
			out = append(out, map[string]any{"id": i + 1, "body": s, "user": map[string]any{"login": "github-actions[bot]"}})
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /repos/o/r/pulls/1/reviews", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.reviews = append(f.reviews, body)
		f.mu.Unlock()
		writeJSON(w, map[string]any{"id": 1})
	})
	mux.HandleFunc("POST /repos/o/r/issues/1/comments", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.summaries = append(f.summaries, body["body"].(string))
		f.mu.Unlock()
		writeJSON(w, map[string]any{"id": 1})
	})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

// actionEnvFor is the environment of a GitHub Actions job.
func actionEnvFor(t *testing.T, gh *fakeGitHub, event string) env {
	t.Helper()
	dir := t.TempDir()
	eventPath := filepath.Join(dir, "event.json")
	require.NoError(t, os.WriteFile(eventPath, []byte(event), 0o600))
	return env{
		"GITHUB_TOKEN":        testToken,
		"GITHUB_EVENT_PATH":   eventPath,
		"GITHUB_REPOSITORY":   "o/r",
		"GITHUB_API_URL":      gh.URL,
		"GITHUB_WORKSPACE":    dir,
		"GITHUB_STEP_SUMMARY": filepath.Join(dir, "step_summary.md"),
	}
}

const prEventJSON = `{"action":"labeled","pull_request":{"number":1,"labels":[{"name":"ai-review"}],` +
	`"base":{"sha":"` + baseSHA + `"},"head":{"sha":"` + headSHA + `"}}}`

func TestRunAction_EndToEnd(t *testing.T) {
	gh := newFakeGitHub(t, "linters:\n  golangci: false\nmax_comments: 5\nrules: Wrap errors with %w.\n")
	llm, prompts := fakeOllama(t, `{"summary":"SQL injection.","findings":[`+
		`{"path":"cache/cache.go","line":23,"severity":"error","category":"security","message":"SQL built with Sprintf."}]}`)

	e := actionEnvFor(t, gh, prEventJSON)
	e["INPUT_PROVIDER"], e["INPUT_MODEL"], e["INPUT_BASE-URL"] = "ollama", "qwen2.5-coder", llm.URL
	e["INPUT_API-KEY"] = testAPIKey
	var out, errOut bytes.Buffer
	require.Equal(t, exitOK, run(nil, e.get, &out, &errOut), errOut.String())

	// Config came from the base commit: rules reached the prompt.
	require.Len(t, *prompts, 1)
	assert.Contains(t, (*prompts)[0], "Wrap errors with %w.")

	require.Len(t, gh.reviews, 1)
	assert.Equal(t, headSHA, gh.reviews[0]["commit_id"])
	comments := gh.reviews[0]["comments"].([]any)
	require.Len(t, comments, 1)
	assert.Equal(t, "cache/cache.go", comments[0].(map[string]any)["path"])

	require.Len(t, gh.summaries, 1)
	sha, ok := report.SummarySHA(gh.summaries[0])
	require.True(t, ok)
	assert.Equal(t, headSHA, sha)
	assert.Contains(t, gh.summaries[0], "SQL injection.")

	step, err := os.ReadFile(e["GITHUB_STEP_SUMMARY"])
	require.NoError(t, err)
	assert.Contains(t, string(step), "ollama / qwen2.5-coder (prompt v1)")
	assert.Contains(t, string(step), "500 in / 50 out")

	for _, a := range gh.auth {
		assert.Equal(t, "Bearer "+testToken, a)
	}
	assert.NotContains(t, errOut.String(), testToken, "the token is never logged")
	assert.NotContains(t, errOut.String(), testAPIKey, "the API key is never logged")

	// The same event again: already reviewed, nothing new is posted.
	errOut.Reset()
	require.Equal(t, exitOK, run(nil, e.get, &out, &errOut), errOut.String())
	assert.Len(t, *prompts, 1)
	assert.Len(t, gh.reviews, 1)
	assert.Contains(t, errOut.String(), "already reviewed")
}

func TestRunAction_FailOpenWithoutAPIKey(t *testing.T) {
	gh := newFakeGitHub(t, "linters:\n  golangci: false\n")
	e := actionEnvFor(t, gh, prEventJSON) // googleai by default, no key
	var out, errOut bytes.Buffer
	require.Equal(t, exitOK, run(nil, e.get, &out, &errOut), errOut.String())

	require.Len(t, gh.summaries, 1)
	assert.Contains(t, gh.summaries[0], "LLM review disabled")
	assert.Contains(t, gh.summaries[0], "AI_REVIEW_API_KEY is not set")
	_, ok := report.SummarySHA(gh.summaries[0])
	assert.False(t, ok, "the head is not marked as reviewed")
	assert.Empty(t, gh.reviews)
}

func TestRunAction_FailOpenWhenGitHubIsDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"Not Found"}`)
	}))
	t.Cleanup(srv.Close)
	gh := &fakeGitHub{Server: srv}
	e := actionEnvFor(t, gh, prEventJSON)
	var out, errOut bytes.Buffer
	assert.Equal(t, exitOK, run(nil, e.get, &out, &errOut))
	step, err := os.ReadFile(e["GITHUB_STEP_SUMMARY"])
	require.NoError(t, err)
	assert.Contains(t, string(step), "cannot load the pull request")
}

func TestRunAction_ConfigErrors(t *testing.T) {
	gh := newFakeGitHub(t, "")
	tests := map[string]func(env){
		"no token":           func(e env) { delete(e, "GITHUB_TOKEN") },
		"no event path":      func(e env) { delete(e, "GITHUB_EVENT_PATH") },
		"bad repository":     func(e env) { e["GITHUB_REPOSITORY"] = "just-a-name" },
		"missing event file": func(e env) { e["GITHUB_EVENT_PATH"] = filepath.Join(t.TempDir(), "absent.json") },
		"invalid input":      func(e env) { e["INPUT_MIN-SEVERITY"] = "fatal" },
	}
	for name, mod := range tests {
		t.Run(name, func(t *testing.T) {
			e := actionEnvFor(t, gh, prEventJSON)
			mod(e)
			var out, errOut bytes.Buffer
			assert.Equal(t, exitConfigError, run(nil, e.get, &out, &errOut))
			assert.Contains(t, errOut.String(), "configuration error")
		})
	}

	t.Run("not a pull_request event", func(t *testing.T) {
		e := actionEnvFor(t, gh, `{"ref":"refs/heads/main"}`)
		var out, errOut bytes.Buffer
		assert.Equal(t, exitConfigError, run(nil, e.get, &out, &errOut))
		assert.Contains(t, errOut.String(), "the event has no pull_request")
	})
	t.Run("invalid config at the base commit", func(t *testing.T) {
		bad := newFakeGitHub(t, "max_coments: 5\n")
		e := actionEnvFor(t, bad, prEventJSON)
		var out, errOut bytes.Buffer
		assert.Equal(t, exitConfigError, run(nil, e.get, &out, &errOut))
		assert.Contains(t, errOut.String(), "at base 0000000")
		assert.Empty(t, bad.summaries)
	})
}

func TestRunAction_NotAssigned(t *testing.T) {
	gh := newFakeGitHub(t, "")
	e := actionEnvFor(t, gh, `{"action":"synchronize","pull_request":{"number":1,"labels":[{"name":"bug"}],`+
		`"base":{"sha":"`+baseSHA+`"},"head":{"sha":"`+headSHA+`"}}}`)
	var out, errOut bytes.Buffer
	require.Equal(t, exitOK, run(nil, e.get, &out, &errOut), errOut.String())
	assert.Empty(t, gh.reviews)
	assert.Empty(t, gh.summaries)
	step, err := os.ReadFile(e["GITHUB_STEP_SUMMARY"])
	require.NoError(t, err)
	assert.Contains(t, string(step), "not assigned to the AI reviewer")
}

func TestEventAssigned(t *testing.T) {
	ev := func(js string) prEvent {
		var e prEvent
		require.NoError(t, json.Unmarshal([]byte(js), &e))
		return e
	}
	tests := []struct {
		name      string
		event     string
		reviewers []string
		want      bool
	}{
		{"label", `{"pull_request":{"labels":[{"name":"AI-Review"}]}}`, nil, true},
		{"other label", `{"pull_request":{"labels":[{"name":"bug"}]}}`, []string{"bug"}, false},
		{"requested login", `{"action":"review_requested","requested_reviewer":{"login":"Review-Bot"}}`,
			[]string{"review-bot"}, true},
		{"still requested on push", `{"action":"synchronize","pull_request":{"requested_reviewers":[{"login":"alice"},{"login":"review-bot"}]}}`,
			[]string{"@review-bot"}, true},
		{"requested team", `{"action":"review_requested","requested_team":{"slug":"go-reviewers"}}`,
			[]string{"@acme/go-reviewers"}, true},
		{"team on push", `{"pull_request":{"requested_teams":[{"slug":"go-reviewers"}]}}`, []string{"go-reviewers"}, true},
		{"someone else", `{"action":"review_requested","requested_reviewer":{"login":"alice"}}`,
			[]string{"review-bot"}, false},
		{"no reviewers configured", `{"action":"review_requested","requested_reviewer":{"login":"alice"}}`, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, why := ev(tt.event).assigned(tt.reviewers)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.want, why != "")
		})
	}
}

func TestFirstEnv(t *testing.T) {
	e := env{"B": " b ", "C": "c"}
	assert.Equal(t, "b", firstEnv(e.get, "A", "B", "C"))
	assert.Empty(t, firstEnv(e.get, "A"))
	assert.False(t, strings.Contains(firstEnv(e.get, "C"), " "))
}
