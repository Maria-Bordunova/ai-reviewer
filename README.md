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

## Quick start

> **New to GitHub Actions?** Follow the step-by-step guide (in Russian):
> [docs/GETTING-STARTED.md](docs/GETTING-STARTED.md). It goes from zero to the first
> review, covers publishing the Action and getting the API key, and has a
> troubleshooting section. This section is the short version.

This section is for a repository that wants its pull requests reviewed (a
*consumer*). You add three things to it:

| What | Where | Why |
|---|---|---|
| An API key of the LLM provider | repository secret `AI_REVIEW_API_KEY` | the model is a paid external service; the key must not be in the code |
| A workflow file | `.github/workflows/ai-review.yml` | tells GitHub when to run the reviewer and with which permissions |
| A label | `ai-review` in the repository labels | marks the pull requests that should be reviewed |

A config file (`.github/ai-review.yml`) is optional: without it the defaults are used.

### Before you start

- **The Action must be released.** The workflow uses `Maria-Bordunova/ai-reviewer@v1`,
  and that only works after the maintainer has published version `v1`. Two things
  must exist:
  - the git tag `v1` in this repository;
  - a **public** image `ghcr.io/maria-bordunova/ai-pr-reviewer:v1`.

  If either is missing, every run fails at the "Set up job" step (see
  [Troubleshooting](#troubleshooting)). How to publish: [Publishing a release](#publishing-a-release).
- **The repository is on GitHub** and GitHub Actions is enabled for it (Settings →
  Actions → General).
- **Pull requests come from branches of the same repository.** Pull requests from forks
  are skipped by design (see [Security](#security-and-limitations)).
- **The code is Go** for the linter part. The LLM part reviews any language.

### Step 1. Get an API key and save it as a secret

*Why:* the reviewer sends the changed code to an LLM provider, and the provider needs
a key. A secret keeps the key out of the code and out of the logs.

1. Get a key. For the default provider (Gemini), open
   [Google AI Studio](https://aistudio.google.com/apikey) and click *Create API key*.
   For other providers, see [Providers](#providers).
2. In **your** repository, open Settings → Secrets and variables → Actions and click
   *New repository secret*.
3. Name: `AI_REVIEW_API_KEY` (exactly this name). Value: the key. Click *Add secret*.

Without the secret the reviewer still runs, but only golangci-lint. The summary then
says "LLM review disabled: llm: AI_REVIEW_API_KEY is not set".

### Step 2. Add the workflow file

*Why:* a GitHub Action runs only when a workflow in your repository calls it. The
workflow decides on which events to run, which pull requests qualify, and which
permissions the job gets.

1. In your repository, create the file `.github/workflows/ai-review.yml`. The folder
   `.github/workflows` is where GitHub looks for workflows.
2. Copy the whole content of [`examples/workflow.yml`](examples/workflow.yml) into it.
3. Commit the file to the **default branch** (usually `main`), for example through a
   small pull request that you merge.

The workflow must reach the default branch because GitHub runs a `pull_request`
workflow from the PR merged into its base branch. A pull request opened before the
workflow existed gets it automatically. A pull request with merge conflicts gets no
runs at all until the conflicts are resolved.

What the important lines do:

```yaml
on:
  pull_request:
    types: [labeled, synchronize, review_requested, reopened]   # (1)

permissions:                                                       # (2)
  contents: read
  pull-requests: write

concurrency:                                                       # (3)
  group: ai-review-${{ github.event.pull_request.number }}
  cancel-in-progress: true

jobs:
  review:
    if: >-                                                         # (4)
      github.event.pull_request.head.repo.full_name == github.repository &&
      contains(github.event.pull_request.labels.*.name, 'ai-review')
    runs-on: ubuntu-latest                                         # (5)
    steps:
      - uses: actions/checkout@v7.0.1                              # (6)
        with:
          ref: ${{ github.event.pull_request.head.sha }}
          fetch-depth: 0
          persist-credentials: false
      - uses: Maria-Bordunova/ai-reviewer@v1                       # (7)
        with:
          api-key: ${{ secrets.AI_REVIEW_API_KEY }}                # (8)
```

1. **Events:**
   - `labeled`: a label was added;
   - `synchronize`: new commits were pushed;
   - `review_requested`: a reviewer was requested;
   - `reopened`: the PR was reopened.
2. **Permissions of the job's token:** read the code, write review comments. Nothing
   else is needed.
3. **Concurrency:** a newer push cancels a review that is still running for the same PR.
4. **Which PRs are reviewed:** the PR comes from this repository (not a fork) and
   has the `ai-review` label. Other runs show as *skipped* and cost nothing.
5. **Runner:** Docker actions need a Linux runner.
6. **Checkout:** gets the PR code for golangci-lint.
   - `ref`: the PR commit itself, not GitHub's merge commit.
   - `fetch-depth: 0`: the full history, because the linter compares against the base
     commit.
   - `persist-credentials: false`: the token is not left in `.git/config`.
7. **The reviewer.** `@v1` is the latest 1.x release.
8. **The key** from Step 1. The GitHub token is passed automatically; you do not need
   to add it.

### Step 3. Create the label

*Why:* the label is how you choose the pull requests to review. Reviewing every PR
would cost tokens and add noise.

1. In your repository, open the *Issues* (or *Pull requests*) tab and click *Labels*,
   then *New label*.
2. Name: `ai-review` (exactly this, lowercase). The color does not matter. Click
   *Create label*.

### Step 4. Try it

1. Open a pull request that changes some `.go` files, or take an existing one.
2. Add the `ai-review` label (right sidebar → *Labels*).
3. Open the *Actions* tab. A run named **ai-review** starts. The first run takes 3–5
   minutes: it downloads the image and your Go modules.
4. When it finishes, the pull request has:
   - **a review** with inline comments on the changed lines. Each comment shows its
     severity, its category and its source (`golangci` or `llm`);
   - **an "🤖 AI review" comment** with a summary, the findings outside the changed
     lines, the skipped files and the warnings. It is edited on every run, not
     duplicated.
5. The run page (*Actions* → the run → *Summary*) shows a report: provider, model,
   number of files and findings, tokens, time per stage and warnings.

From then on, every push to this PR is reviewed again, but only the new commits. To
review the same commit again, add a new commit. Removing and re-adding the label on
an already reviewed commit does nothing. To stop the reviews, remove the label.

### Step 5 (optional). Configure

Create `.github/ai-review.yml` to change the provider, the language of the comments,
the limits, or to add your team's rules. Start from
[`examples/ai-review.yml`](examples/ai-review.yml); see [Configuration](#configuration).

Changes to this file take effect only after they are merged into the base branch. The
file is read from the PR base commit, so that a pull request cannot change how it is
reviewed.

### Optional: trigger by requesting a review

You can also start a review by requesting one from a chosen user or team. A bot cannot
be requested as a reviewer in GitHub, so use a real account (for example a dedicated
"machine user" added as a collaborator) or a team. List it in two places, which must
match:

```yaml
    if: >-
      github.event.pull_request.head.repo.full_name == github.repository &&
      (
        contains(github.event.pull_request.labels.*.name, 'ai-review') ||
        contains(fromJSON('["ai-review-bot"]'), github.event.requested_reviewer.login)
      )
    ...
      - uses: Maria-Bordunova/ai-reviewer@v1
        with:
          api-key: ${{ secrets.AI_REVIEW_API_KEY }}
          reviewers: ai-review-bot
```

The `if:` check saves runner minutes. The `reviewers` input is checked again inside
the reviewer, because `if:` cannot read inputs.

### Troubleshooting

| What you see | Cause | Fix |
|---|---|---|
| No run in *Actions* at all | the workflow is not on the default branch; a wrong path (it must be `.github/workflows/*.yml`); the PR has merge conflicts; Actions are disabled | check the path and the branch; resolve the conflicts; Settings → Actions → General → allow actions |
| The run is grey, *skipped* | the `if:` did not match: no `ai-review` label (check the spelling), or the PR is from a fork | add the label; fork PRs are not supported |
| `Unable to resolve action Maria-Bordunova/ai-reviewer@v1` / `unable to find version v1` | the Action has not been released yet | the maintainer publishes `v1` ([Publishing a release](#publishing-a-release)) |
| `... is not allowed to be used in <repo>` | your organization allows only selected actions | Settings → Actions → General → *Allow … and select non-…, actions*: add `Maria-Bordunova/ai-reviewer@*` (or ask an admin) |
| `denied` / `unauthorized` when pulling `ghcr.io/maria-bordunova/ai-pr-reviewer` | the image is private or missing | the maintainer makes the GHCR package public |
| `Resource not accessible by integration` in the log, no comments | the job token cannot write to pull requests | keep the `permissions:` block; if your organization caps token permissions, ask an admin to allow `pull-requests: write` |
| Summary: "LLM review disabled: AI_REVIEW_API_KEY is not set" | the secret is missing, misspelled, or the PR is from Dependabot (it has no access to normal secrets) | create the secret with the exact name; for Dependabot add the same secret under Settings → Secrets → *Dependabot* |
| Summary warning "golangci-lint did not complete: … base commit … is not in the checkout" | the checkout is shallow | `fetch-depth: 0` in the checkout step |
| Warning from golangci-lint about cgo or a missing C compiler | a package needs cgo | known limitation; the LLM review still runs |
| Run fails with exit code 1, "configuration error" in the log | invalid `.github/ai-review.yml` (unknown key, wrong value) or input | the log names the key; fix the file on the base branch |
| The run succeeds but nothing new appears | the head commit was already reviewed, or the PR has no reviewable files (only excluded, deleted or binary files) | push a new commit; check *Skipped files* in the summary |

The full log is in *Actions* → the run → the `review` job → the step
`Maria-Bordunova/ai-reviewer@v1`. Each line is JSON; warnings have `"level":"WARN"`.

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

## Publishing a release

For the maintainer of this repository. Consumers use `@v1`, so a release is needed
once before anyone can use the Action, and again for each new version.

1. Merge the changes into `main` and wait for a green `ci` run.
2. Create and push a version tag:

   ```sh
   git checkout main && git pull
   git tag v1.0.0
   git push origin v1.0.0
   ```

3. The *release* workflow starts (*Actions* → *release*). It runs the tests and lint,
   builds the image and pushes it to GHCR as `v1.0.0` and `v1`. Then it moves the git
   tag `v1` to this commit. That tag is what `uses: …@v1` resolves to.
4. **Only once, after the first release: make the image public.** GHCR creates new
   packages as private, and other repositories cannot pull a private image. On GitHub,
   open your profile → *Packages* → `ai-pr-reviewer` → *Package settings* → *Change
   visibility* → *Public*.
5. Check from any machine:

   ```sh
   docker pull ghcr.io/maria-bordunova/ai-pr-reviewer:v1
   git ls-remote --tags https://github.com/Maria-Bordunova/ai-reviewer v1
   ```

A tag with a suffix (`v1.1.0-rc.1`) is a pre-release. It publishes `v1.1.0-rc.1` but
does not move `v1`, so consumers are not affected.

**Trying it before a release.** In this repository you do not need a release. The
[`self-review.yml`](.github/workflows/self-review.yml) workflow builds the image from
the pull request's own `Dockerfile`. Add the `AI_REVIEW_API_KEY` secret here and put
the `ai-review` label on a pull request.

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
- **Release.** See [Publishing a release](#publishing-a-release).
- **Docs.** Decisions not covered by the ADRs are in
  [docs/DECISIONS-LOG.md](docs/DECISIONS-LOG.md). The development log is
  [docs/AI_LOG.md](docs/AI_LOG.md).
