# ai-reviewer

AI review of GitHub pull requests: golangci-lint findings plus an LLM review (via
[Genkit](https://github.com/firebase/genkit)), published as inline comments and a summary.

> Work in progress (TASK-001). The full README — quick start, configuration,
> providers, security — is written in stage 8. Architecture: [docs/adr](docs/adr),
> contracts: [docs/CONTRACTS.md](docs/CONTRACTS.md).

## Local smoke test (LLM layer)

The LLM layer can be run locally on a PR description and a diff, without GitHub and
without the linter. The result is printed as JSON; logs go to stderr.

The key is read **only** from the `AI_REVIEW_API_KEY` environment variable. Never put
it into files or command-line arguments that end up in shell history or logs.

```sh
# 1. Key (Google AI Studio: https://aistudio.google.com/apikey)
read -rs AI_REVIEW_API_KEY && export AI_REVIEW_API_KEY

# 2. Review the bundled sample (testdata/smoke: a Go file with deliberate bugs)
go run ./cmd/ai-reviewer -event testdata/smoke/event.json -diff testdata/smoke/pr.diff
#    or: make smoke-local
```

Your own change:

```sh
git diff origin/main...HEAD > /tmp/pr.diff
go run ./cmd/ai-reviewer -event testdata/smoke/event.json -diff /tmp/pr.diff
```

Provider and model come from the usual configuration: Action inputs as environment
variables override `.github/ai-review.yml`, which overrides the defaults
(`googleai` / `gemini-3.7-flash`).

```sh
INPUT_PROVIDER=anthropic go run ./cmd/ai-reviewer -event … -diff …            # claude-opus-5-5
INPUT_PROVIDER=openai-compatible INPUT_BASE_URL=https://openrouter.ai/api/v1 \
  INPUT_MODEL=qwen/qwen3-coder go run ./cmd/ai-reviewer -event … -diff …
INPUT_PROVIDER=ollama INPUT_MODEL=qwen2.5-coder go run ./cmd/ai-reviewer -event … -diff …  # no key needed
```

Expected: `findings` point at added lines of `cache/cache.go` (SQL injection, nil map
write, data race, swallowed error), `warnings` is empty. Exit code 0; 1 on a
configuration error; 2 if the input cannot be read or every LLM batch failed.

A minimal connectivity check (one tiny request): `make smoke-llm`
(`AI_REVIEW_PROVIDER`, `AI_REVIEW_MODEL`, `AI_REVIEW_BASE_URL` optional).

## Development

```sh
make build test lint
go test -race -tags integration -run Integration ./...   # needs git and golangci-lint
```
