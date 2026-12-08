# ai-reviewer

A GitHub Action that reviews Go pull requests with two layers: **golangci-lint**
(deterministic) and an **LLM** (semantic, through [Genkit](https://github.com/firebase/genkit)).
The result is one pull request review with inline comments on the changed lines,
plus one "sticky" summary comment that is updated rather than duplicated.

- **Only assigned PRs are reviewed:** those with the `ai-review` label, or with a review
  requested from a login or team you configure.
- **Only changes are reviewed:**
  - golangci-lint reports only issues introduced by the PR (`--new-from-rev`);
  - the LLM sees only the patches;
  - a new push to the PR is reviewed incrementally, from the previously reviewed
    commit to the new head.
- **No duplicates:** re-runs and new pushes do not repeat comments that are already posted.
- **Never blocks the merge (fail-open):** if the LLM, the linter or the GitHub API
  fails, the job still succeeds and the summary says what went wrong.
- **Your choice of provider:** Gemini (default), Claude, any OpenAI-compatible endpoint
  (Qwen through DashScope or OpenRouter, vLLM…), or self-hosted Ollama.

Architecture: [ADR-0001](docs/adr/0001-architecture-v1.md), [ADR-0002](docs/adr/0002-mcp-integration.md).
Every interface, format and guarantee is in [docs/CONTRACTS.md](docs/CONTRACTS.md).

## Quick start (5 minutes)

1. **Add the secret.** Get an API key (for the default provider, from
   [Google AI Studio](https://aistudio.google.com/apikey)). In your repository, go to
   Settings → Secrets and variables → Actions → *New repository secret* and add it as
   `AI_REVIEW_API_KEY`.
2. **Add the workflow.** Copy [`examples/workflow.yml`](examples/workflow.yml) to
   `.github/workflows/ai-review.yml`. Its key part:

   ```yaml
   on:
     pull_request:
       types: [labeled, synchronize, review_requested, reopened]
   permissions:
     contents: read
     pull-requests: write
   jobs:
     review:
       if: >-
         github.event.pull_request.head.repo.full_name == github.repository &&
         contains(github.event.pull_request.labels.*.name, 'ai-review')
       runs-on: ubuntu-latest
       steps:
         - uses: actions/checkout@v7.0.1
           with:
             ref: ${{ github.event.pull_request.head.sha }}
             fetch-depth: 0              # golangci-lint needs the base commit
             persist-credentials: false
         - uses: Maria-Bordunova/ai-reviewer@v1
           with:
             api-key: ${{ secrets.AI_REVIEW_API_KEY }}
   ```

3. **Create the label.** Create an `ai-review` label (Issues → Labels → *New label*)
   and put it on a pull request.

Within a few minutes the PR gets a review with inline comments and an
"🤖 AI review" summary comment. A detailed report (provider, model, tokens, duration
of each stage, warnings) appears in the job's summary page. Every later push to that
PR is reviewed incrementally. Remove the label to stop.

**Optional: trigger by requesting a review.** You can also start a review by requesting
one from a user or team. Bots cannot be requested as reviewers in GitHub, so use a real
login, for example a machine user, or a team. Add it in two places:
- the `reviewers` input;
- the `if:` condition of the workflow (see `examples/workflow.yml`).

## Configuration

Settings come from three sources; a higher one overrides a lower one:
1. Action inputs (`with:`);
2. `.github/ai-review.yml`;
3. built-in defaults.

The config file is read **from the PR base commit**, so a pull request cannot loosen
the rules it is reviewed with. A typo in a key is a configuration error, not a silent
default. The annotated example with every key is
[`examples/ai-review.yml`](examples/ai-review.yml).

```yaml
provider: googleai          # googleai | anthropic | openai-compatible | ollama
language: ru                # language of the comments
min_severity: warning       # info | warning | error
max_comments: 20
exclude: ["docs/**"]        # vendor/, *.pb.go, *_gen.go, lock files are always excluded
linters:
  golangci: true            # uses your repository's .golangci.yml
rules: |                    # team rules for the LLM
  - Wrap errors with %w and add context.
  - context.Context is the first parameter; no global state.
```

**Team rules.** Rules such as project layout, naming or error handling go into
`rules`. They are passed to the model as project rules. A rule cannot change the
review task or the answer format. This repository's own
[`.github/ai-review.yml`](.github/ai-review.yml) is an example.

**Inputs:**

| Input | Default | Meaning |
|---|---|---|
| `github-token` | `${{ github.token }}` | needs `contents: read`, `pull-requests: write` |
| `api-key` | — | LLM key; without it only the linter runs, and the summary says the LLM review is disabled |
| `provider`, `model`, `base-url` | from the config file | LLM provider; see Providers below |
| `min-severity` | from the config file (`warning`) | minimum severity of inline comments |
| `reviewers` | from the config file | logins or teams whose review request triggers a review |
| `config-path` | `.github/ai-review.yml` | path of the config file |

The Action has no outputs. Its results are the comments on the PR and the job summary.

## Providers

| Provider | Configuration | Key |
|---|---|---|
| **Gemini** (default) | `provider: googleai`; model `gemini-3.7-flash` | Google AI Studio key |
| **Claude** | `provider: anthropic`; model `claude-opus-5-5` (or set `model: claude-sonnet-5-5`, cheaper) | Anthropic API key |
| **Qwen through DashScope** | `provider: openai-compatible`; `base_url: https://dashscope-intl.aliyuncs.com/compatible-mode/v1`; `model`, e.g. `qwen3-coder-plus` | DashScope key |
| **Qwen through OpenRouter** | `provider: openai-compatible`; `base_url: https://openrouter.ai/api/v1`; `model: qwen/qwen3-coder` | OpenRouter key |
| **Any OpenAI-compatible endpoint** (OpenAI, DeepSeek, vLLM…) | `provider: openai-compatible`; `base_url` and `model` | optional |
| **Ollama** (self-hosted) | `provider: ollama`; `model` (e.g. `qwen2.5-coder`); `base_url` | optional |

The key is always `AI_REVIEW_API_KEY` (input `api-key`), whatever the provider. Model
answers are validated against a JSON schema. An invalid answer is retried once, then
that batch of files is skipped with a warning.

**Ollama.** Inside the Action, `localhost` is the action's own container, so Ollama
must run on a host the runner can reach. Set `base_url` to that host: a self-hosted
runner next to Ollama, or an internal server.

## Security and limitations

- **What is sent to the provider.** The provider receives the PR title, its
  description and the patches of the reviewed files, not the whole repository. Check
  that this is acceptable for your code. For code that must not leave your
  infrastructure, use `ollama` or a self-hosted OpenAI-compatible endpoint.
- **Forks are not supported.** The workflow `if:` skips pull requests from forks. Such
  PRs get no secrets and a read-only token anyway. `pull_request_target` is deliberately
  not used: it would run with secrets on untrusted code.
- **Trust boundary: collaborators with write access.** With `pull_request`, the workflow
  file comes from the PR branch, so the author of a same-repository PR can change the
  workflow and its inputs. The config file is read from the base commit. Inputs set in
  the workflow still override it, so this does not protect against someone who can
  push to the repository.
- **Minimal permissions:** `contents: read` and `pull-requests: write`. The checkout
  does not keep the token (`persist-credentials: false`). Tokens and keys are never
  logged.
- **Prompt injection.**
  - PR content goes to the model only as data, inside delimited blocks.
  - The model has no tools.
  - The model's answer is accepted only if it matches the JSON schema, and only
    findings that point at changed lines are published.
  - The worst a hostile PR can achieve is wrong or missing comments on itself.
- **Advisory only.** The review uses `COMMENT`; it never requests changes or fails a
  check. LLM findings can be wrong.
- **Limits.**
  - Linting covers Go only. The LLM layer works for any language.
  - Files over `max_files` or `max_patch_bytes`, binary files and generated files are
    not reviewed; the summary lists them.
  - The image has no C compiler, so packages that build only with cgo cannot be
    type-checked by golangci-lint. You get a warning, not a failure.
  - Comments are posted only on added lines. Findings elsewhere go to the summary.
  - On self-hosted runners whose user is not UID 1001, writing the job summary may
    fail. You get a warning, not a failure.

## Local run

Run the LLM layer on a PR description and a diff, without GitHub and without the
linter. The result is printed as JSON to stdout; logs go to stderr.

The key is read **only** from the `AI_REVIEW_API_KEY` environment variable. Never put
it into files or command-line arguments that end up in shell history.

```sh
read -rs AI_REVIEW_API_KEY && export AI_REVIEW_API_KEY

# The bundled sample (testdata/smoke: a Go file with deliberate bugs); or: make smoke-local
go run ./cmd/ai-reviewer -event testdata/smoke/event.json -diff testdata/smoke/pr.diff

# Your own change
git diff origin/main...HEAD > /tmp/pr.diff
go run ./cmd/ai-reviewer -event testdata/smoke/event.json -diff /tmp/pr.diff

# Other providers: inputs as environment variables
INPUT_PROVIDER=anthropic go run ./cmd/ai-reviewer -event … -diff …
INPUT_PROVIDER=openai-compatible INPUT_BASE_URL=https://openrouter.ai/api/v1 \
  INPUT_MODEL=qwen/qwen3-coder go run ./cmd/ai-reviewer -event … -diff …
INPUT_PROVIDER=ollama INPUT_MODEL=qwen2.5-coder go run ./cmd/ai-reviewer -event … -diff …   # no key
```

On the sample, expect findings on added lines of `cache/cache.go` (SQL injection, nil
map write, data race, swallowed error) and an empty `warnings` list. Exit codes:
- 0: success;
- 1: configuration error;
- 2: the input cannot be read, or every LLM batch failed.

`make smoke-llm` sends one tiny request to check the key and the model.

## Docker image

The `Dockerfile` builds a static `ai-reviewer` binary in a `golang:alpine` stage. The
runtime image contains that binary, `golangci-lint` (copied from the official
`golangci/golangci-lint:v2.15.0-alpine`) and `git`.

**Why `golang:alpine` and not distroless or scratch.** At run time golangci-lint
type-checks your code through `go list`, so it needs the Go toolchain. `--new-from-rev`
needs `git`. Distroless has neither, and adding them by hand is fragile. Alpine is the
smallest official image that ships Go.

Both base images are pinned by tag and digest. The container runs as UID 1001, the
runner user on GitHub-hosted runners. So it does not run as root and can still write
to the mounted workspace.

## Development

```sh
make build test lint                                      # build, unit tests with -race, golangci-lint
go test -race -tags integration -run Integration ./...    # needs git and golangci-lint
make docker                                               # ghcr.io/maria-bordunova/ai-pr-reviewer:dev
```

- **Layout:**
  - `cmd/ai-reviewer`: entry point;
  - `internal/review`: ports and pipeline;
  - adapters in `internal/vcs/github`, `internal/lint/golangci`, `internal/llm/genkit`;
  - `internal/diff`, `internal/report` and `internal/config`.
- **Tests.** Tests use fakes and `httptest`; none needs network or keys. CI checks:
  - build, tests, integration tests, lint;
  - coverage of `internal/...` (at least 70%);
  - that the Docker image builds and passes a smoke test.
- **Dogfooding.** [`self-review.yml`](.github/workflows/self-review.yml) reviews this
  repository's PRs that carry the `ai-review` label. It builds the image from the PR's
  own `Dockerfile`.
- **Release.** Push a tag `vX.Y.Z`. [`release.yml`](.github/workflows/release.yml) runs
  the tests and lint, pushes a multi-arch image to GHCR as `vX.Y.Z` and `vX`, and moves
  the git tag `vX`. Pre-releases (`v1.1.0-rc.1`) do not move `vX`. After the first
  release, make the GHCR package public, or other repositories cannot pull it.
- **Docs.** Decisions not covered by the ADRs are in
  [docs/DECISIONS-LOG.md](docs/DECISIONS-LOG.md). The development log is
  [docs/AI_LOG.md](docs/AI_LOG.md).
