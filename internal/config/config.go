// Package config loads the reviewer configuration from .github/ai-review.yml,
// applies defaults and GitHub Action inputs (INPUT_* environment variables) and validates it.
//
// Precedence: Action inputs > config file > built-in defaults.
// Secrets (API keys, tokens) are never part of Config.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/glob"
)

// DefaultPath is the config file location inside the checked-out repository.
const DefaultPath = ".github/ai-review.yml"

// Providers supported by the LLM adapter.
const (
	ProviderAnthropic        = "anthropic"
	ProviderOpenAICompatible = "openai-compatible"
	ProviderOllama           = "ollama"
	ProviderGoogleAI         = "googleai" // Google AI Studio (Gemini API), API key auth
)

// Default models used when no model is configured. openai-compatible and ollama
// have no sensible default and require an explicit model.
const (
	DefaultAnthropicModel = "claude-opus-5-5"
	DefaultGoogleAIModel  = "gemini-3.7-flash"
)

// BuiltinExclude are path globs that are always skipped (ADR-0001 §4.3),
// in addition to the user-provided Exclude list.
var BuiltinExclude = []string{
	"vendor/**",
	"**/vendor/**",
	"**/*.pb.go",
	"**/*_gen.go",
	"**/go.sum",
	"**/package-lock.json",
	"**/yarn.lock",
	"**/pnpm-lock.yaml",
	"**/Cargo.lock",
	"**/poetry.lock",
}

// ErrInvalid wraps every configuration error, so callers can map it to exit code 1.
var ErrInvalid = errors.New("invalid configuration")

// Linters toggles deterministic linters.
type Linters struct {
	Golangci bool `yaml:"golangci"`
}

// Config is the effective reviewer configuration.
type Config struct {
	Provider       string          `yaml:"provider"`
	Model          string          `yaml:"model"`
	BaseURL        string          `yaml:"base_url"`
	Language       string          `yaml:"language"`
	MinSeverity    domain.Severity `yaml:"min_severity"`
	MaxComments    int             `yaml:"max_comments"`
	MaxFiles       int             `yaml:"max_files"`
	MaxPatchBytes  int             `yaml:"max_patch_bytes"`
	MaxBatchChars  int             `yaml:"max_batch_chars"`
	LLMConcurrency int             `yaml:"llm_concurrency"`
	RequestTimeout time.Duration   `yaml:"request_timeout"`
	Exclude        []string        `yaml:"exclude"`
	Linters        Linters         `yaml:"linters"`
	Rules          string          `yaml:"rules"`
	Reviewers      []string        `yaml:"reviewers"`
}

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		Provider:       ProviderGoogleAI,
		Language:       "ru",
		MinSeverity:    domain.SeverityWarning,
		MaxComments:    20,
		MaxFiles:       50,
		MaxPatchBytes:  64 * 1024,
		MaxBatchChars:  60_000,
		LLMConcurrency: 3,
		RequestTimeout: 120 * time.Second,
		Linters:        Linters{Golangci: true},
	}
}

// ExcludePatterns returns built-in and user exclusion globs.
func (c Config) ExcludePatterns() []string {
	out := make([]string, 0, len(BuiltinExclude)+len(c.Exclude))
	out = append(out, BuiltinExclude...)
	return append(out, c.Exclude...)
}

// Parse decodes YAML on top of the defaults. Unknown keys are rejected so that
// typos do not silently fall back to defaults. Empty input yields the defaults.
func Parse(data []byte) (Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%w: parse yaml: %w", ErrInvalid, err)
	}
	return cfg, nil
}

// Load reads the config file at p. A missing file is not an error: defaults are returned.
func Load(p string) (Config, error) {
	data, err := os.ReadFile(p) //nolint:gosec // path comes from the trusted Action input / default
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("%w: read %s: %w", ErrInvalid, p, err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", p, err)
	}
	return cfg, nil
}

// input reads an Action input. GitHub keeps hyphens in INPUT_* names for Docker actions
// (INPUT_BASE-URL), which are awkward to set locally, so the underscore form is accepted too.
func input(getenv func(string) string, name string) string {
	key := "INPUT_" + strings.ToUpper(name)
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return strings.TrimSpace(getenv(strings.ReplaceAll(key, "-", "_")))
}

// PathFromInputs returns the config path from the config-path input or DefaultPath.
func PathFromInputs(getenv func(string) string) string {
	if p := input(getenv, "config-path"); p != "" {
		return p
	}
	return DefaultPath
}

// ApplyInputs overrides config values with non-empty Action inputs.
func (c *Config) ApplyInputs(getenv func(string) string) error {
	if v := input(getenv, "provider"); v != "" {
		c.Provider = v
	}
	if v := input(getenv, "model"); v != "" {
		c.Model = v
	}
	if v := input(getenv, "base-url"); v != "" {
		c.BaseURL = v
	}
	if v := input(getenv, "min-severity"); v != "" {
		s, err := domain.ParseSeverity(v)
		if err != nil {
			return fmt.Errorf("%w: input min-severity: %w", ErrInvalid, err)
		}
		c.MinSeverity = s
	}
	if v := input(getenv, "reviewers"); v != "" {
		c.Reviewers = splitList(v)
	}
	return nil
}

// splitList splits a comma- or newline-separated list, dropping blanks and a leading '@'.
func splitList(v string) []string {
	fields := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' })
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimPrefix(strings.TrimSpace(f), "@"); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// applyDerived fills values that depend on other fields.
func (c *Config) applyDerived() {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	if c.Model == "" {
		switch c.Provider {
		case ProviderAnthropic:
			c.Model = DefaultAnthropicModel
		case ProviderGoogleAI:
			c.Model = DefaultGoogleAIModel
		}
	}
}

// Validate checks the configuration and reports all problems at once.
func (c Config) Validate() error {
	var errs []error
	switch c.Provider {
	case ProviderAnthropic, ProviderOllama, ProviderGoogleAI:
	case ProviderOpenAICompatible:
		if c.BaseURL == "" {
			errs = append(errs, errors.New("base_url is required for provider openai-compatible"))
		}
	default:
		errs = append(errs, fmt.Errorf("provider %q is not supported (want anthropic|openai-compatible|ollama|googleai)", c.Provider))
	}
	if c.Model == "" {
		errs = append(errs, fmt.Errorf("model is required for provider %q", c.Provider))
	}
	if c.BaseURL != "" && !strings.HasPrefix(c.BaseURL, "http://") && !strings.HasPrefix(c.BaseURL, "https://") {
		errs = append(errs, fmt.Errorf("base_url %q must start with http:// or https://", c.BaseURL))
	}
	if strings.TrimSpace(c.Language) == "" {
		errs = append(errs, errors.New("language must not be empty"))
	}
	if !c.MinSeverity.Valid() {
		errs = append(errs, fmt.Errorf("min_severity %v is invalid", c.MinSeverity))
	}
	for name, v := range map[string]int{
		"max_comments":    c.MaxComments,
		"max_files":       c.MaxFiles,
		"max_patch_bytes": c.MaxPatchBytes,
		"max_batch_chars": c.MaxBatchChars,
		"llm_concurrency": c.LLMConcurrency,
	} {
		if v <= 0 {
			errs = append(errs, fmt.Errorf("%s must be > 0, got %d", name, v))
		}
	}
	if c.RequestTimeout <= 0 {
		errs = append(errs, fmt.Errorf("request_timeout must be > 0, got %s", c.RequestTimeout))
	}
	for _, g := range c.Exclude {
		if err := glob.Validate(g); err != nil {
			errs = append(errs, fmt.Errorf("exclude: %w", err))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalid, errors.Join(errs...))
}

// Resolve builds the effective configuration for an Action run:
// defaults → file (from config-path input) → inputs → derived values → validation.
func Resolve(getenv func(string) string) (Config, error) {
	cfg, err := Load(PathFromInputs(getenv))
	if err != nil {
		return Config{}, err
	}
	return finish(cfg, getenv)
}

// ResolveData is Resolve with the config file content supplied by the caller
// (for the Action: the file at the PR base commit, fetched through the API, so a
// pull request cannot change the configuration it is reviewed with). nil data
// means "no file". source names the file in error messages.
func ResolveData(data []byte, source string, getenv func(string) string) (Config, error) {
	cfg := Default()
	if data != nil {
		var err error
		if cfg, err = Parse(data); err != nil {
			return Config{}, fmt.Errorf("%s: %w", source, err)
		}
	}
	return finish(cfg, getenv)
}

func finish(cfg Config, getenv func(string) string) (Config, error) {
	if err := cfg.ApplyInputs(getenv); err != nil {
		return Config{}, err
	}
	cfg.applyDerived()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
