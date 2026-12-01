//go:build integration

package genkit

import (
	"cmp"
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

// TestIntegration_LLMLive calls the real provider. Skipped unless AI_REVIEW_API_KEY
// is set. AI_REVIEW_PROVIDER (default googleai), AI_REVIEW_MODEL and
// AI_REVIEW_BASE_URL select the endpoint.
//
//	AI_REVIEW_API_KEY=... go test -tags integration -run LLMLive -v ./internal/llm/genkit
func TestIntegration_LLMLive(t *testing.T) {
	key := os.Getenv(APIKeyEnv)
	if key == "" {
		t.Skip(APIKeyEnv + " is not set")
	}
	provider := cmp.Or(os.Getenv("AI_REVIEW_PROVIDER"), config.ProviderGoogleAI)
	model := os.Getenv("AI_REVIEW_MODEL")
	if model == "" {
		model = map[string]string{
			config.ProviderGoogleAI:  config.DefaultGoogleAIModel,
			config.ProviderAnthropic: config.DefaultAnthropicModel,
		}[provider]
	}
	ctx := context.Background()
	c, err := New(ctx, Options{
		Provider: provider,
		Model:    model,
		BaseURL:  os.Getenv("AI_REVIEW_BASE_URL"),
		APIKey:   key,
		Timeout:  60 * time.Second,
		Logger:   slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	require.NoError(t, err)

	u, err := c.Ping(ctx)
	require.NoError(t, err)
	t.Logf("%s/%s: input_tokens=%d output_tokens=%d", provider, model, u.InputTokens, u.OutputTokens)
}
