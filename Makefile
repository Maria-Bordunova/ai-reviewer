# GHCR requires lowercase names; the Go module path keeps the original case
# (github.com/Maria-Bordunova/ai-reviewer, see go.mod).
OWNER   ?= maria-bordunova
IMAGE   ?= ghcr.io/$(OWNER)/ai-pr-reviewer
VERSION ?= dev

.PHONY: build test cover lint docker tidy smoke-llm smoke-local

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/ai-reviewer ./cmd/ai-reviewer

test:
	go test -race -coverprofile=coverage.out ./...

cover: test
	go tool cover -func=coverage.out | tail -1

lint:
	golangci-lint run

docker:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

tidy:
	go mod tidy

# Live LLM ping. Needs AI_REVIEW_API_KEY; AI_REVIEW_PROVIDER (default googleai),
# AI_REVIEW_MODEL and AI_REVIEW_BASE_URL are optional.
smoke-llm:
	go test -tags integration -count=1 -run LLMLive -v ./internal/llm/genkit

# Local review of testdata/smoke with the provider from inputs/config (README, "Local smoke test").
smoke-local:
	go run ./cmd/ai-reviewer -event testdata/smoke/event.json -diff testdata/smoke/pr.diff
