package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type env map[string]string

func (e env) get(k string) string { return e[k] }

func baseEnv(t *testing.T) env {
	t.Helper()
	return env{"INPUT_CONFIG_PATH": filepath.Join(t.TempDir(), "absent.yml")}
}

var (
	smokeEvent = filepath.Join("..", "..", "testdata", "smoke", "event.json")
	smokeDiff  = filepath.Join("..", "..", "testdata", "smoke", "pr.diff")
)

func TestRun_Flags(t *testing.T) {
	var out, errOut bytes.Buffer
	e := baseEnv(t)
	e["INPUT_PROVIDER"] = "nope"
	assert.Equal(t, exitConfigError, run([]string{"-event", smokeEvent, "-diff", smokeDiff}, e.get, &out, &errOut))
	assert.Equal(t, exitConfigError, run([]string{"-event", smokeEvent}, baseEnv(t).get, &out, &errOut), "-diff missing")
	assert.Equal(t, exitConfigError, run([]string{"-bogus"}, baseEnv(t).get, &out, &errOut))
}

// The local run end to end against a fake Ollama server.
func TestRun_LocalSmokeWithFakeOllama(t *testing.T) {
	srv, prompts := fakeOllama(t, `{"summary":"SQL injection and a data race.","findings":[`+
		`{"path":"cache/cache.go","line":23,"severity":"error","category":"security","message":"SQL built with Sprintf.","suggestion":"Use a placeholder."}]}`)

	e := baseEnv(t)
	e["INPUT_PROVIDER"], e["INPUT_MODEL"], e["INPUT_BASE_URL"] = "ollama", "qwen2.5-coder", srv.URL
	var out, errOut bytes.Buffer
	code := run([]string{"-event", smokeEvent, "-diff", smokeDiff}, e.get, &out, &errOut)
	require.Equal(t, exitOK, code, errOut.String())

	var rep localReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &rep), out.String())
	assert.Equal(t, "ollama", rep.Provider)
	assert.Equal(t, "v1", rep.PromptVersion)
	assert.Equal(t, []string{"cache/cache.go"}, rep.Reviewed)
	assert.Equal(t, "SQL injection and a data race.", rep.Summary)
	require.Len(t, rep.Findings, 1)
	assert.Equal(t, localFinding{Path: "cache/cache.go", Line: 23, Severity: "error", Category: "security",
		Message: "SQL built with Sprintf.", Suggestion: "Use a placeholder."}, rep.Findings[0])
	assert.Equal(t, 500, rep.InputTokens)

	require.Len(t, *prompts, 1)
	assert.Contains(t, (*prompts)[0], "Add user cache")
	assert.Contains(t, (*prompts)[0], "23 + |")
}

// fakeOllama answers every chat request with answer and records the requests.
func fakeOllama(t *testing.T, answer string) (*httptest.Server, *[]string) {
	t.Helper()
	var (
		mu      sync.Mutex
		prompts []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/show":
			_, _ = io.WriteString(w, `{"capabilities":["completion"]}`)
		case "/api/chat":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			prompts = append(prompts, string(b))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "m", "done": true, "created_at": "2026-12-01T00:00:00Z",
				"message":           map[string]any{"role": "assistant", "content": answer},
				"prompt_eval_count": 500, "eval_count": 50,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &prompts
}

func TestRun_LocalErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	e := baseEnv(t)
	code := run([]string{"-event", "missing.json", "-diff", smokeDiff}, e.get, &out, &errOut)
	assert.Equal(t, exitLocalError, code)
	assert.Contains(t, errOut.String(), "read event")

	// googleai without a key: clear error, key name in the message.
	errOut.Reset()
	code = run([]string{"-event", smokeEvent, "-diff", smokeDiff}, e.get, &out, &errOut)
	assert.Equal(t, exitLocalError, code)
	assert.True(t, strings.Contains(errOut.String(), "AI_REVIEW_API_KEY is not set"), errOut.String())
}
