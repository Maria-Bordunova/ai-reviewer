# GHCR requires lowercase names; the Go module path keeps the original case
# (github.com/Maria-Bordunova/ai-reviewer, see go.mod).
OWNER   ?= maria-bordunova
IMAGE   ?= ghcr.io/$(OWNER)/ai-pr-reviewer
VERSION ?= dev

.PHONY: build test cover lint docker tidy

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

