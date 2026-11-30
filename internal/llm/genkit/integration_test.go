//go:build integration

package genkit

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

// TestIntegration_GoogleAILive calls the real Gemini API (Google AI Studio).
// Skipped unless AI_REVIEW_API_KEY is set; AI_REVIEW_MODEL overrides the model.
//
//	AI_REVIEW_API_KEY=... go test -tags integration -run GoogleAILive -v ./internal/llm/genkit
func TestIntegration_GoogleAILive(t *testing.T) {
	key := os.Getenv(APIKeyEnv)
	if key == "" {
		t.Skip(APIKeyEnv + " is not set")
	}
	model := os.Getenv("AI_REVIEW_MODEL")
	if model == "" {
		model = config.DefaultGoogleAIModel
	}
	ctx := context.Background()
	c, err := New(ctx, Options{
		Provider: config.ProviderGoogleAI,
		Model:    model,
		APIKey:   key,
		Timeout:  60 * time.Second,
		Logger:   slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	require.NoError(t, err)

	u, err := c.Ping(ctx)
	require.NoError(t, err)
	t.Logf("model %s: input_tokens=%d output_tokens=%d", model, u.InputTokens, u.OutputTokens)
}
