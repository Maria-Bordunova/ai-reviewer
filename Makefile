# OWNER is the GitHub owner used for the image name. The Go module path
# (github.com/OWNER/ai-pr-reviewer) is replaced with: make rename-owner OWNER=<name>
OWNER   ?= OWNER
IMAGE   ?= ghcr.io/$(OWNER)/ai-pr-reviewer
VERSION ?= dev
MODULE  := $(shell go list -m)

.PHONY: build test cover lint docker tidy rename-owner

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

rename-owner:
	@test "$(OWNER)" != "OWNER" || (echo "usage: make rename-owner OWNER=<github-owner>" && exit 1)
	go mod edit -module github.com/$(OWNER)/ai-pr-reviewer
	grep -rl --exclude-dir=.git 'github.com/OWNER/ai-pr-reviewer' . | xargs -r sed -i 's#github.com/OWNER/ai-pr-reviewer#github.com/$(OWNER)/ai-pr-reviewer#g'
	grep -rl --exclude-dir=.git 'ghcr.io/OWNER/' . | xargs -r sed -i 's#ghcr.io/OWNER/#ghcr.io/$(OWNER)/#g'
