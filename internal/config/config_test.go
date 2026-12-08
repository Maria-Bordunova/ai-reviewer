package config

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/glob"
)

// env is a fake getenv backed by a map.
type env map[string]string

func (e env) get(k string) string { return e[k] }

// writeConfig writes a config file into a temp dir and returns env pointing to it.
func writeConfig(t *testing.T, content string, extra env) env {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ai-review.yml")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	e := env{"INPUT_CONFIG-PATH": p}
	maps.Copy(e, extra)
	return e
}

func TestResolve_DefaultsWhenFileMissing(t *testing.T) {
	cfg, err := Resolve(env{"INPUT_CONFIG_PATH": filepath.Join(t.TempDir(), "absent.yml")}.get)
	require.NoError(t, err)

	want := Default()
	want.Model = DefaultGoogleAIModel
	assert.Equal(t, want, cfg)
	assert.Equal(t, ProviderGoogleAI, cfg.Provider)
	assert.Equal(t, domain.SeverityWarning, cfg.MinSeverity)
	assert.Equal(t, 3, cfg.LLMConcurrency)
	assert.True(t, cfg.Linters.Golangci)
}

func TestResolve_EmptyAndCommentOnlyFile(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "comments": "# nothing here\n"} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Resolve(writeConfig(t, content, nil).get)
			require.NoError(t, err)
			assert.Equal(t, DefaultGoogleAIModel, cfg.Model)
			assert.Equal(t, 20, cfg.MaxComments)
		})
	}
}

func TestResolve_FullFile(t *testing.T) {
	const content = `
provider: openai-compatible
model: qwen-max
base_url: https://dashscope-intl.aliyuncs.com/compatible-mode/v1
language: en
min_severity: error
max_comments: 5
max_files: 10
max_patch_bytes: 1000
max_batch_chars: 2000
llm_concurrency: 2
request_timeout: 30s
exclude: ["**/*.pb.go", "vendor/**", "**/mocks/**"]
linters:
  golangci: false
rules: |
  - wrap errors with %w
reviewers: [alice, bob]
`
	cfg, err := Resolve(writeConfig(t, content, nil).get)
	require.NoError(t, err)
	assert.Equal(t, Config{
		Provider:       ProviderOpenAICompatible,
		Model:          "qwen-max",
		BaseURL:        "https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
		Language:       "en",
		MinSeverity:    domain.SeverityError,
		MaxComments:    5,
		MaxFiles:       10,
		MaxPatchBytes:  1000,
		MaxBatchChars:  2000,
		LLMConcurrency: 2,
		RequestTimeout: 30 * time.Second,
		Exclude:        []string{"**/*.pb.go", "vendor/**", "**/mocks/**"},
		Linters:        Linters{Golangci: false},
		Rules:          "- wrap errors with %w\n",
		Reviewers:      []string{"alice", "bob"},
	}, cfg)
}

func TestResolve_PartialFileKeepsDefaults(t *testing.T) {
	cfg, err := Resolve(writeConfig(t, "max_comments: 7\nlinters: {}\n", nil).get)
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.MaxComments)
	assert.Equal(t, 50, cfg.MaxFiles)
	assert.True(t, cfg.Linters.Golangci, "empty linters map must keep defaults")
}

func TestResolve_Invalid(t *testing.T) {
	tests := []struct {
		name    string
		content string
		inputs  env
		wantErr string
	}{
		{"unknown provider", "provider: gemini\nmodel: x\n", nil, `provider "gemini" is not supported`},
		{"bad severity", "min_severity: critical\n", nil, `unknown severity "critical"`},
		{"zero max_comments", "max_comments: 0\n", nil, "max_comments must be > 0"},
		{"negative max_files", "max_files: -1\n", nil, "max_files must be > 0"},
		{"negative concurrency", "llm_concurrency: -3\n", nil, "llm_concurrency must be > 0"},
		{"zero timeout", "request_timeout: 0s\n", nil, "request_timeout must be > 0"},
		{"bad duration", "request_timeout: soon\n", nil, "parse yaml"},
		{"unknown key", "max_comment: 5\n", nil, "field max_comment not found"},
		{"broken yaml", "provider: [anthropic\n", nil, "parse yaml"},
		{"wrong type", "max_files: many\n", nil, "parse yaml"},
		{"openai without base_url", "provider: openai-compatible\nmodel: gpt\n", nil, "base_url is required"},
		{"ollama without model", "provider: ollama\n", nil, `model is required for provider "ollama"`},
		{"bad base_url scheme", "provider: ollama\nmodel: qwen\nbase_url: localhost:11434\n", nil, "must start with http"},
		{"bad glob", "exclude: ['src/[abc']\n", nil, `bad pattern "src/[abc"`},
		{"empty glob", "exclude: ['']\n", nil, "empty pattern"},
		{"empty language", "language: ' '\n", nil, "language must not be empty"},
		{"bad severity input", "", env{"INPUT_MIN-SEVERITY": "fatal"}, "input min-severity"},
		{"bad provider input", "", env{"INPUT_PROVIDER": "nope"}, `provider "nope"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Resolve(writeConfig(t, tt.content, tt.inputs).get)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalid)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestResolve_ReportsAllErrors(t *testing.T) {
	_, err := Resolve(writeConfig(t, "max_comments: 0\nmax_files: 0\nprovider: x\nmodel: m\n", nil).get)
	require.Error(t, err)
	for _, s := range []string{"max_comments", "max_files", `provider "x"`} {
		assert.Contains(t, err.Error(), s)
	}
}

func TestResolve_InputsOverrideFile(t *testing.T) {
	const content = "provider: anthropic\nmodel: claude-x\nmin_severity: info\nreviewers: [carol]\n"
	tests := []struct {
		name   string
		inputs env
		check  func(t *testing.T, c Config)
	}{
		{
			name:   "no inputs keeps file",
			inputs: env{},
			check: func(t *testing.T, c Config) {
				assert.Equal(t, "claude-x", c.Model)
				assert.Equal(t, domain.SeverityInfo, c.MinSeverity)
				assert.Equal(t, []string{"carol"}, c.Reviewers)
			},
		},
		{
			name: "hyphenated names as set by GitHub",
			inputs: env{
				"INPUT_PROVIDER":     "openai-compatible",
				"INPUT_MODEL":        "qwen-plus",
				"INPUT_BASE-URL":     "https://openrouter.ai/api/v1",
				"INPUT_MIN-SEVERITY": "ERROR",
				"INPUT_REVIEWERS":    "@alice, bob\n my-org/team ,",
			},
			check: func(t *testing.T, c Config) {
				assert.Equal(t, ProviderOpenAICompatible, c.Provider)
				assert.Equal(t, "qwen-plus", c.Model)
				assert.Equal(t, "https://openrouter.ai/api/v1", c.BaseURL)
				assert.Equal(t, domain.SeverityError, c.MinSeverity)
				assert.Equal(t, []string{"alice", "bob", "my-org/team"}, c.Reviewers)
			},
		},
		{
			name:   "underscore names for local runs",
			inputs: env{"INPUT_BASE_URL": "http://localhost:11434", "INPUT_PROVIDER": "ollama", "INPUT_MODEL": "qwen2.5-coder"},
			check: func(t *testing.T, c Config) {
				assert.Equal(t, ProviderOllama, c.Provider)
				assert.Equal(t, "http://localhost:11434", c.BaseURL)
			},
		},
		{
			name:   "blank inputs are ignored",
			inputs: env{"INPUT_MODEL": "  ", "INPUT_MIN-SEVERITY": ""},
			check: func(t *testing.T, c Config) {
				assert.Equal(t, "claude-x", c.Model)
				assert.Equal(t, domain.SeverityInfo, c.MinSeverity)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Resolve(writeConfig(t, content, tt.inputs).get)
			require.NoError(t, err)
			tt.check(t, cfg)
		})
	}
}

func TestResolve_DefaultModels(t *testing.T) {
	for provider, want := range map[string]string{
		"Anthropic": DefaultAnthropicModel,
		"googleai":  DefaultGoogleAIModel,
	} {
		cfg, err := Resolve(writeConfig(t, "", env{"INPUT_PROVIDER": provider}).get)
		require.NoError(t, err, provider)
		assert.Equal(t, want, cfg.Model, provider)
	}

	cfg, err := Resolve(writeConfig(t, "provider: googleai\nmodel: gemini-2.5-pro\n", nil).get)
	require.NoError(t, err)
	assert.Equal(t, ProviderGoogleAI, cfg.Provider)
	assert.Equal(t, "gemini-2.5-pro", cfg.Model, "explicit model wins")
}

func TestResolve_ReadsDefaultPathFromWorkdir(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".github", "ai-review.yml"), []byte("max_comments: 3\n"), 0o600))
	t.Chdir(dir)

	cfg, err := Resolve(env{}.get)
	require.NoError(t, err)
	assert.Equal(t, 3, cfg.MaxComments, "config at .github/ai-review.yml must be picked up without inputs")
}

func TestLoad_ReadError(t *testing.T) {
	_, err := Load(t.TempDir()) // a directory cannot be read as a file
	require.ErrorIs(t, err, ErrInvalid)
}

func TestPathFromInputs(t *testing.T) {
	// Literal on purpose: this is a public contract (ADR-0001 §4.8), not just a constant.
	assert.Equal(t, ".github/ai-review.yml", DefaultPath)
	assert.Equal(t, DefaultPath, PathFromInputs(env{}.get))
	assert.Equal(t, "cfg.yml", PathFromInputs(env{"INPUT_CONFIG-PATH": "cfg.yml"}.get))
	assert.Equal(t, "cfg2.yml", PathFromInputs(env{"INPUT_CONFIG_PATH": "cfg2.yml"}.get))
}

func TestExcludePatterns(t *testing.T) {
	c := Default()
	c.Exclude = []string{"docs/**"}
	got := c.ExcludePatterns()
	assert.Equal(t, append(append([]string{}, BuiltinExclude...), "docs/**"), got)
	for _, g := range got {
		assert.NoError(t, glob.Validate(g))
	}
}

func TestResolveData(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	cfg, err := ResolveData(nil, "base:.github/ai-review.yml", env(nil))
	require.NoError(t, err)
	assert.Equal(t, ProviderGoogleAI, cfg.Provider)
	assert.Equal(t, DefaultGoogleAIModel, cfg.Model)

	cfg, err = ResolveData([]byte("max_comments: 5\nrules: be strict\n"), "x", env(map[string]string{"INPUT_MIN-SEVERITY": "error"}))
	require.NoError(t, err)
	assert.Equal(t, 5, cfg.MaxComments)
	assert.Equal(t, "be strict", cfg.Rules)
	assert.Equal(t, domain.SeverityError, cfg.MinSeverity)

	_, err = ResolveData([]byte("max_coments: 5\n"), "base:.github/ai-review.yml", env(nil))
	require.ErrorIs(t, err, ErrInvalid)
	assert.ErrorContains(t, err, "base:.github/ai-review.yml")

	_, err = ResolveData([]byte("max_comments: 0\n"), "x", env(nil))
	require.ErrorIs(t, err, ErrInvalid)
}

// The documented example config must stay valid and match the defaults it claims.
func TestExampleConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "ai-review.yml"))
	require.NoError(t, err)
	cfg, err := ResolveData(data, "examples/ai-review.yml", func(string) string { return "" })
	require.NoError(t, err)
	def := Default()
	assert.Equal(t, def.Provider, cfg.Provider)
	assert.Equal(t, def.MinSeverity, cfg.MinSeverity)
	assert.Equal(t, def.MaxComments, cfg.MaxComments)
	assert.Equal(t, def.MaxFiles, cfg.MaxFiles)
	assert.Equal(t, def.MaxPatchBytes, cfg.MaxPatchBytes)
	assert.Equal(t, def.MaxBatchChars, cfg.MaxBatchChars)
	assert.Equal(t, def.LLMConcurrency, cfg.LLMConcurrency)
	assert.Equal(t, def.RequestTimeout, cfg.RequestTimeout)
	assert.Equal(t, def.Linters, cfg.Linters)
	assert.NotEmpty(t, cfg.Rules)
}
