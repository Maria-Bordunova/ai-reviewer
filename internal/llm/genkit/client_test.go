package genkit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

const fakeKey = "test-key-not-a-secret"

type seenRequest struct {
	Path, APIKey string
	Body         map[string]any
}

// fakeGemini emulates the Gemini API generateContent endpoint.
type fakeGemini struct {
	*httptest.Server
	mu    sync.Mutex
	seen  []seenRequest
	reply func(w http.ResponseWriter)
}

func newFakeGemini(t *testing.T, text string) *fakeGemini {
	t.Helper()
	f := &fakeGemini{}
	f.reply = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": text}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 11, "candidatesTokenCount": 3, "totalTokenCount": 14},
		})
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.mu.Lock()
		f.seen = append(f.seen, seenRequest{Path: r.URL.Path, APIKey: r.Header.Get("x-goog-api-key"), Body: body})
		f.mu.Unlock()
		f.reply(w)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGemini) requests() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest(nil), f.seen...)
}

func newGoogleAI(t *testing.T, baseURL string, log *slog.Logger) *Client {
	t.Helper()
	c, err := New(context.Background(), Options{
		Provider: config.ProviderGoogleAI,
		Model:    "gemini-test",
		BaseURL:  baseURL,
		APIKey:   fakeKey,
		Timeout:  5 * time.Second,
		Logger:   log,
	})
	require.NoError(t, err)
	return c
}

func TestGoogleAI_PingRequestShape(t *testing.T) {
	f := newFakeGemini(t, `{"ok": true}`)
	var logs bytes.Buffer
	c := newGoogleAI(t, f.URL, slog.New(slog.NewJSONHandler(&logs, nil)))

	u, err := c.Ping(context.Background())
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 11, OutputTokens: 3}, u)

	reqs := f.requests()
	require.Len(t, reqs, 1)
	r := reqs[0]
	assert.True(t, strings.HasSuffix(r.Path, "/models/gemini-test:generateContent"), r.Path)
	assert.Equal(t, fakeKey, r.APIKey, "key is sent as a header")

	gen, _ := r.Body["generationConfig"].(map[string]any)
	require.NotNil(t, gen, "%v", r.Body)
	assert.InDelta(t, float64(Temperature), gen["temperature"], 1e-6)
	assert.Contains(t, r.Body, "systemInstruction", "system prompt is a separate turn")

	assert.Contains(t, logs.String(), `"msg":"llm call finished"`)
	assert.NotContains(t, logs.String(), fakeKey)
}

func TestGoogleAI_StructuredOutput(t *testing.T) {
	type out struct {
		Summary  string `json:"summary"`
		Findings []struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		} `json:"findings"`
	}
	f := newFakeGemini(t, "```json\n{\"summary\":\"ok\",\"findings\":[{\"path\":\"a.go\",\"line\":3}]}\n```")
	c := newGoogleAI(t, f.URL, nil)

	got, _, err := GenerateData[out](context.Background(), c, "sys", "user")
	require.NoError(t, err)
	assert.Equal(t, "ok", got.Summary)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, "a.go", got.Findings[0].Path)
	assert.Equal(t, 3, got.Findings[0].Line)
}

func TestGoogleAI_Errors(t *testing.T) {
	// Invalid JSON from the model.
	f := newFakeGemini(t, "not json at all")
	_, err := newGoogleAI(t, f.URL, nil).Ping(context.Background())
	require.Error(t, err)

	// ok=false.
	f = newFakeGemini(t, `{"ok": false}`)
	_, err = newGoogleAI(t, f.URL, nil).Ping(context.Background())
	require.ErrorContains(t, err, "ok=true")

	// API error (e.g. invalid key): the key must not leak into the error.
	f = newFakeGemini(t, "")
	f.reply = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid.","status":"INVALID_ARGUMENT"}}`))
	}
	_, err = newGoogleAI(t, f.URL, nil).Ping(context.Background())
	require.ErrorContains(t, err, "API key not valid")
	assert.NotContains(t, err.Error(), fakeKey)
}

func TestNew_Validation(t *testing.T) {
	ctx := context.Background()
	_, err := New(ctx, Options{Provider: config.ProviderGoogleAI, Model: "m"})
	require.ErrorIs(t, err, ErrNoAPIKey)

	_, err = New(ctx, Options{Provider: config.ProviderGoogleAI, APIKey: fakeKey})
	require.ErrorContains(t, err, "model is empty")

	_, err = New(ctx, Options{Provider: "nope", Model: "m", APIKey: fakeKey})
	require.ErrorContains(t, err, "not supported")

	_, err = New(ctx, Options{Provider: config.ProviderAnthropic, Model: "m"})
	require.ErrorIs(t, err, ErrNoAPIKey)

	_, err = New(ctx, Options{Provider: config.ProviderOpenAICompatible, Model: "m", APIKey: fakeKey})
	require.ErrorContains(t, err, "base_url is required")
}
