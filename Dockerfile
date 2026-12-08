# syntax=docker/dockerfile:1

# Base images are pinned by tag and digest (reproducible builds; Dependabot can
# bump both). Why golang:alpine and not distroless: see README, "Docker image".
ARG GO_IMAGE=golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280
ARG GOLANGCI_IMAGE=golangci/golangci-lint:v2.15.0-alpine@sha256:2ba875b990f1d8501ad4ec19be1ea0701e316ec3a4b764f7b129f62f01318bbf

# --- build: a static binary --------------------------------------------------
# Cross-compiled on the build platform: no emulation for multi-arch images.
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=${TARGETOS} GOARCH=${TARGETARCH}
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ai-reviewer ./cmd/ai-reviewer

FROM ${GOLANGCI_IMAGE} AS golangci

# --- runtime: the Go toolchain (golangci-lint type-checks the consumer's code),
# golangci-lint and git (--new-from-rev); runs as a non-root user ------------
FROM ${GO_IMAGE}
RUN apk add --no-cache git ca-certificates \
    && git config --system --add safe.directory '*'
COPY --from=golangci /usr/bin/golangci-lint /usr/local/bin/golangci-lint
COPY --from=build /out/ai-reviewer /usr/local/bin/ai-reviewer

# UID 1001 is the runner user on GitHub-hosted runners: it owns the mounted
# workspace and the file-command files ($GITHUB_STEP_SUMMARY). Go and linter
# caches live in /tmp so that no writable HOME is needed. No C compiler in the
# image: CGO_ENABLED=0 (cgo-only packages are reported by the linter as errors,
# which is fail-open). GOTOOLCHAIN=auto fetches a newer Go if go.mod asks for it.
ENV GOROOT=/usr/local/go \
    GOPATH=/tmp/go \
    GOCACHE=/tmp/go-cache \
    GOLANGCI_LINT_CACHE=/tmp/golangci-cache \
    CGO_ENABLED=0 \
    GOTOOLCHAIN=auto
USER 1001:1001

ENTRYPOINT ["/usr/local/bin/ai-reviewer"]
