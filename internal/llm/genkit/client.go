package genkit

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	antsdk "github.com/anthropics/anthropic-sdk-go"
	antopt "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/core/api"
	gk "github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/anthropic"
	"github.com/firebase/genkit/go/plugins/compat_oai"
	"github.com/firebase/genkit/go/plugins/googlegenai"
	"github.com/firebase/genkit/go/plugins/ollama"
	"github.com/openai/openai-go"
	oaiopt "github.com/openai/openai-go/option"
	"google.golang.org/genai"

	"github.com/Maria-Bordunova/ai-reviewer/internal/config"
)

// APIKeyEnv is the only place the provider key is read from (ADR-0001 §4.4).
const APIKeyEnv = "AI_REVIEW_API_KEY" //nolint:gosec // G101: env variable name, not a credential

// Temperature is fixed for reproducible reviews (ADR-0001 §4.4). It is not sent to
// Anthropic: current Claude models reject sampling parameters.
const Temperature float32 = 0.2

// AnthropicMaxTokens bounds one Claude answer (the API requires max_tokens; the
// plugin default of 4096 is tight once adaptive thinking is counted). It stays
// below the SDK's non-streaming limit.
const AnthropicMaxTokens = 16000

// DefaultOllamaURL is used when provider is ollama and base_url is empty.
const DefaultOllamaURL = "http://localhost:11434"

// ErrNoAPIKey is returned when a provider that needs a key gets none.
var ErrNoAPIKey = errors.New("llm: " + APIKeyEnv + " is not set")

// Options configures the Genkit client.
type Options struct {
	Provider string // config.Provider*
	Model    string // provider-local model id, e.g. "gemini-3.7-flash"
	BaseURL  string // endpoint override; required for openai-compatible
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
		plugin api.Plugin
		ref    ai.ModelRef
	)
	// Every plugin gets the key explicitly: left empty, the plugins fall back to their
	// own environment variables (GEMINI_API_KEY, ANTHROPIC_API_KEY, ...) and some panic.
	switch opts.Provider {
	case config.ProviderGoogleAI:
		if opts.APIKey == "" {
			return nil, ErrNoAPIKey
		}
		plugin = &googlegenai.GoogleAI{APIKey: opts.APIKey, BaseURL: opts.BaseURL, HTTPClient: opts.HTTPClient}
		ref = googlegenai.ModelRef("googleai/"+opts.Model, &genai.GenerateContentConfig{
			Temperature: new(Temperature),
		})

	case config.ProviderAnthropic:
		if opts.APIKey == "" {
			return nil, ErrNoAPIKey
		}
		p := &anthropic.Anthropic{APIKey: opts.APIKey, BaseURL: opts.BaseURL}
		if opts.HTTPClient != nil {
			p.Opts = append(p.Opts, antopt.WithHTTPClient(opts.HTTPClient))
		}
		plugin = p
		ref = anthropic.ModelRef(opts.Model, &antsdk.MessageNewParams{MaxTokens: AnthropicMaxTokens})

	case config.ProviderOpenAICompatible:
		if opts.BaseURL == "" {
			return nil, errors.New("llm: base_url is required for provider openai-compatible")
		}
		if opts.APIKey == "" {
			// Self-hosted endpoints (vLLM, LiteLLM without auth) may not need a key.
			opts.Logger.WarnContext(ctx, "llm: "+APIKeyEnv+" is empty, calling the openai-compatible endpoint without auth")
		}
		p := &compat_oai.OpenAICompatible{Provider: config.ProviderOpenAICompatible, APIKey: opts.APIKey, BaseURL: opts.BaseURL}
		if opts.HTTPClient != nil {
			p.Opts = append(p.Opts, oaiopt.WithHTTPClient(opts.HTTPClient))
		}
		plugin = p
		ref = ai.NewModelRef(config.ProviderOpenAICompatible+"/"+opts.Model, &openai.ChatCompletionNewParams{
			Temperature: openai.Float(float64(Temperature)),
		})

	case config.ProviderOllama:
		p := &ollama.Ollama{
			ServerAddress: strings.TrimRight(cmp.Or(opts.BaseURL, DefaultOllamaURL), "/"),
			Timeout:       int(opts.Timeout.Seconds()),
			HTTPClient:    opts.HTTPClient,
		}
		if opts.APIKey != "" { // hosted or proxied Ollama
			p.Headers = http.Header{"Authorization": {"Bearer " + opts.APIKey}}
		}
		plugin = p
		ref = ai.NewModelRef("ollama/"+opts.Model, &ollama.GenerateContentConfig{
			Temperature: new(float64(Temperature)),
		})

	default:
		return nil, fmt.Errorf("llm: provider %q is not supported", opts.Provider)
	}

	g := gk.Init(ctx, gk.WithPlugins(plugin))
	opts.Logger.InfoContext(ctx, "llm client initialized",
		"provider", opts.Provider, "model", opts.Model, "custom_base_url", opts.BaseURL != "")
	return newClient(g, ref, opts.Timeout, opts.Logger), nil
}

func newClient(g *gk.Genkit, ref ai.ModelRef, timeout time.Duration, log *slog.Logger) *Client {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Client{g: g, model: ref, timeout: timeout, log: log}
}

// Usage is the token accounting of one call.
type Usage struct {
	InputTokens, OutputTokens int
}

func (u *Usage) add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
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
