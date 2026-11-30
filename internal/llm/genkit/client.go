package genkit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/firebase/genkit/go/ai"
	gk "github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/googlegenai"
	"google.golang.org/genai"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

// APIKeyEnv is the only place the provider key is read from (ADR-0001 §4.4).
const APIKeyEnv = "AI_REVIEW_API_KEY" //nolint:gosec // G101: env variable name, not a credential

// Temperature is fixed for reproducible reviews (ADR-0001 §4.4).
const Temperature float32 = 0.2

// ErrNoAPIKey is returned when a provider that needs a key gets none.
var ErrNoAPIKey = errors.New("llm: " + APIKeyEnv + " is not set")

// Options configures the Genkit client.
type Options struct {
	Provider string // config.Provider*
	Model    string // provider-local model id, e.g. "gemini-3.7-flash"
	BaseURL  string // optional endpoint override (proxy / gateway / tests)
	APIKey   string // secret; never logged
	Timeout  time.Duration
	// HTTPClient overrides the transport (tests). Its Timeout is not used; see Timeout.
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Client is an initialized Genkit instance bound to one provider and model.
type Client struct {
	g       *gk.Genkit
	model   ai.ModelRef
	timeout time.Duration
	log     *slog.Logger
}

// New initializes Genkit with exactly one plugin selected by opts.Provider.
func New(ctx context.Context, opts Options) (*Client, error) {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 120 * time.Second
	}
	if strings.TrimSpace(opts.Model) == "" {
		return nil, errors.New("llm: model is empty")
	}

	var (
		plugin googlegenai.GoogleAI
		ref    ai.ModelRef
	)
	switch opts.Provider {
	case config.ProviderGoogleAI:
		// The plugin falls back to GEMINI_API_KEY/GOOGLE_API_KEY and panics without a key;
		// require our own variable explicitly so there is a single, documented source.
		if opts.APIKey == "" {
			return nil, ErrNoAPIKey
		}
		plugin = googlegenai.GoogleAI{
			APIKey:     opts.APIKey,
			BaseURL:    opts.BaseURL,
			HTTPClient: opts.HTTPClient,
		}
		ref = googlegenai.ModelRef("googleai/"+opts.Model, &genai.GenerateContentConfig{
			Temperature: new(Temperature),
		})
	default:
		// anthropic, openai-compatible and ollama are wired in stage 5.
		return nil, fmt.Errorf("llm: provider %q is not implemented yet", opts.Provider)
	}

	g := gk.Init(ctx, gk.WithPlugins(&plugin))
	opts.Logger.InfoContext(ctx, "llm client initialized",
		"provider", opts.Provider, "model", opts.Model, "custom_base_url", opts.BaseURL != "")
	return &Client{g: g, model: ref, timeout: opts.Timeout, log: opts.Logger}, nil
}

// Usage is the token accounting of one call.
type Usage struct {
	InputTokens, OutputTokens int
}

// GenerateData runs one structured generation: the response must be JSON matching T.
// system and prompt are kept separate so untrusted PR content never lands in the system turn.
func GenerateData[T any](ctx context.Context, c *Client, system, prompt string) (*T, Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	start := time.Now()
	out, resp, err := gk.GenerateData[T](ctx, c.g,
		ai.WithModel(c.model),
		ai.WithSystem(system),
		ai.WithPrompt(prompt),
	)
	var u Usage
	if resp != nil && resp.Usage != nil {
		u = Usage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}
	}
	if err != nil {
		return nil, u, fmt.Errorf("llm: generate: %w", err)
	}
	if out == nil {
		reason := ""
		if resp != nil {
			reason = string(resp.FinishReason)
		}
		return nil, u, fmt.Errorf("llm: no structured output (finish reason %q)", reason)
	}
	c.log.InfoContext(ctx, "llm call finished", "model", c.model.Name(),
		"input_tokens", u.InputTokens, "output_tokens", u.OutputTokens, "duration", time.Since(start).String())
	return out, u, nil
}

// pong is the expected answer to Ping.
type pong struct {
	OK bool `json:"ok"`
}

// Ping performs a tiny structured call to verify the key, model and network path.
func (c *Client) Ping(ctx context.Context) (Usage, error) {
	out, u, err := GenerateData[pong](ctx, c,
		"You are a health check. Reply only with JSON.",
		`Return {"ok": true}.`)
	if err != nil {
		return u, err
	}
	if !out.OK {
		return u, errors.New("llm: ping: model did not return ok=true")
	}
	return u, nil
}
