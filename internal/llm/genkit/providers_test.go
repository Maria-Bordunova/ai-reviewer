package genkit

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

type wireRequest struct {
	Method, Path string
	Header       http.Header
	Body         map[string]any
}

// wireFake answers each path with a canned JSON body and records requests.
type wireFake struct {
	*httptest.Server
	mu   sync.Mutex
	seen []wireRequest
}

func newWireFake(t *testing.T, routes map[string]any) *wireFake {
	t.Helper()
	f := &wireFake{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.mu.Lock()
		f.seen = append(f.seen, wireRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
		f.mu.Unlock()
		resp, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *wireFake) last(path string) (wireRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.seen) - 1; i >= 0; i-- {
		if f.seen[i].Path == path {
			return f.seen[i], true
		}
	}
	return wireRequest{}, false
}

const okJSON = `{"ok": true}`

func TestProviders_WireFormat(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		baseSuf  string // appended to the fake server URL
		apiKey   string
		routes   map[string]any
		path     string
		check    func(t *testing.T, r wireRequest)
	}{
		{
			name:     "anthropic",
			provider: config.ProviderAnthropic,
			apiKey:   fakeKey,
			routes: map[string]any{"/v1/messages": map[string]any{
				"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-test",
				"content":     []any{map[string]any{"type": "text", "text": okJSON}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 11, "output_tokens": 3},
			}},
			path: "/v1/messages",
			check: func(t *testing.T, r wireRequest) {
				assert.Equal(t, fakeKey, r.Header.Get("X-Api-Key"))
				assert.Equal(t, "claude-test", r.Body["model"])
				assert.InDelta(t, AnthropicMaxTokens, r.Body["max_tokens"], 0)
				assert.NotContains(t, r.Body, "temperature", "current Claude models reject sampling params")
				assert.NotEmpty(t, r.Body["system"])
			},
		},
		{
			name:     "openai-compatible",
			provider: config.ProviderOpenAICompatible,
			baseSuf:  "/v1",
			apiKey:   fakeKey,
			routes: map[string]any{"/v1/chat/completions": map[string]any{
				"id": "c1", "object": "chat.completion", "created": 1, "model": "qwen-test",
				"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
					"message": map[string]any{"role": "assistant", "content": okJSON}}},
				"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 3, "total_tokens": 14},
			}},
			path: "/v1/chat/completions",
			check: func(t *testing.T, r wireRequest) {
				assert.Equal(t, "Bearer "+fakeKey, r.Header.Get("Authorization"))
				assert.Equal(t, "qwen-test", r.Body["model"])
				assert.InDelta(t, float64(Temperature), r.Body["temperature"], 1e-6)
				msgs, _ := r.Body["messages"].([]any)
				require.NotEmpty(t, msgs)
				assert.Equal(t, "system", msgs[0].(map[string]any)["role"])
			},
		},
		{
			name:     "ollama",
			provider: config.ProviderOllama,
			apiKey:   fakeKey,
			routes: map[string]any{
				"/api/show": map[string]any{"capabilities": []any{"completion"}},
				"/api/chat": map[string]any{
					"model": "qwen2.5-coder", "created_at": "2026-12-01T00:00:00Z", "done": true,
					"message":           map[string]any{"role": "assistant", "content": okJSON},
					"prompt_eval_count": 11, "eval_count": 3,
				},
			},
			path: "/api/chat",
			check: func(t *testing.T, r wireRequest) {
				assert.Equal(t, "Bearer "+fakeKey, r.Header.Get("Authorization"))
				assert.Equal(t, "qwen2.5-coder", r.Body["model"])
				opts, _ := r.Body["options"].(map[string]any)
				require.NotNil(t, opts, "%v", r.Body)
				assert.InDelta(t, float64(Temperature), opts["temperature"], 1e-6)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newWireFake(t, tt.routes)
			model := map[string]string{
				config.ProviderAnthropic:        "claude-test",
				config.ProviderOpenAICompatible: "qwen-test",
				config.ProviderOllama:           "qwen2.5-coder",
			}[tt.provider]
			c, err := New(context.Background(), Options{
				Provider: tt.provider, Model: model, BaseURL: f.URL + tt.baseSuf,
				APIKey: tt.apiKey, Timeout: 5 * time.Second,
			})
			require.NoError(t, err)

			u, err := c.Ping(context.Background())
			require.NoError(t, err)
			assert.Equal(t, Usage{InputTokens: 11, OutputTokens: 3}, u)

			r, ok := f.last(tt.path)
			require.True(t, ok, "no request to %s; saw %+v", tt.path, f.seen)
			tt.check(t, r)
		})
	}
}

func TestOllama_DefaultURLAndNoKey(t *testing.T) {
	c, err := New(context.Background(), Options{Provider: config.ProviderOllama, Model: "m"})
	require.NoError(t, err, "ollama needs neither key nor base_url")
	assert.NotNil(t, c)

	c, err = New(context.Background(), Options{Provider: config.ProviderOpenAICompatible, Model: "m", BaseURL: "http://127.0.0.1:1/v1"})
	require.NoError(t, err, "openai-compatible without key is allowed (self-hosted)")
	assert.NotNil(t, c)
}
