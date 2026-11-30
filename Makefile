# GHCR requires lowercase names; the Go module path keeps the original case
# (github.com/Maria-Bordunova/ai-reviewer, see go.mod).
OWNER   ?= maria-bordunova
IMAGE   ?= ghcr.io/$(OWNER)/ai-pr-reviewer
VERSION ?= dev

.PHONY: build test cover lint docker tidy smoke-googleai

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ai-reviewer ./cmd/ai-reviewer

test:
	go test -race -coverprofile=coverage.out ./...

cover: test
	go tool cover -func=coverage.out | tail -1

lint:
	golangci-lint run

docker:
	docker build -t $(IMAGE):$(VERSION) .

tidy:
	go mod tidy


# Live call to Google AI Studio (Gemini API). Needs AI_REVIEW_API_KEY in the environment;
# AI_REVIEW_MODEL optionally overrides the default model.
smoke-googleai:
	go test -tags integration -count=1 -run GoogleAILive -v ./internal/llm/genkit
