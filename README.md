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

## Docker image

`Dockerfile` builds a static `ai-reviewer` binary in a `golang:alpine` stage. The
runtime image contains:
- that binary;
- `golangci-lint` (copied from the official `golangci/golangci-lint:v2.15.0-alpine`);
- `git`.

**Why `golang:alpine` and not distroless or scratch.** golangci-lint type-checks your
code at run time through `go list`, so it needs the Go toolchain. `--new-from-rev`
needs `git`. Distroless has neither, and adding them by hand is fragile. Alpine is
the smallest official image that ships Go.

Both base images are pinned by tag and digest. The container runs as UID 1001,
the runner user on GitHub-hosted runners, so it is not root and can still write to
the mounted workspace. It has no C compiler (`CGO_ENABLED=0`): packages that build
only with cgo are reported by the linter as warnings. The review is not blocked.

```sh
make docker            # ghcr.io/maria-bordunova/ai-pr-reviewer:dev
```

Releases: pushing a tag `v1.2.3` runs `.github/workflows/release.yml`:
1. tests and lint;
2. a multi-arch image pushed to GHCR as `v1.2.3` and `v1`;
3. the git tag `v1` moved to the release.

## Development

```sh
make build test lint
go test -race -tags integration -run Integration ./...   # needs git and golangci-lint
```
