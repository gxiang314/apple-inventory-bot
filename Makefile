.PHONY: test test-unit test-e2e test-live lint lint-fix fmt tools hooks build tidy cover release-check

# Pinned so CI, the hooks and a laptop all run the same checks. An unpinned
# @latest turns an upstream release into a build that fails on someone else's
# machine and not yours.
GOLANGCI_VERSION ?= v2.12.2
GOBIN            := $(shell go env GOPATH)/bin
GOLANGCI         := $(GOBIN)/golangci-lint

# Version comes from the nearest tag so a local build reports something true.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//')
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

# Default target mirrors CI's gating order: unit must pass before e2e runs.
test: test-unit test-e2e

# Fast, hermetic. No network, no Docker, no disk-backed database.
test-unit:
	go test ./... -race

# Wires real packages together against fixtures. Still offline.
test-e2e:
	go test -tags=e2e ./...

# Hits the real Apple store. Excluded from PR CI, run on a schedule, because a
# red here means "Apple changed their page", not "this commit is bad".
test-live:
	go test -tags=live -run TestLive -v ./...

cover:
	go test -coverprofile=coverage.out ./... && go tool cover -func=coverage.out | tail -1

# Installs the pinned linter if it is missing or the wrong version.
tools:
	@$(GOLANGCI) --version 2>/dev/null | grep -q "$(GOLANGCI_VERSION:v%=%)" || \
		go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)

# Every build tag, because a linter only sees the files its tag compiles: the
# e2e and live tiers are invisible to a default run and would rot unchecked.
lint: tools
	$(GOLANGCI) run ./...
	$(GOLANGCI) run --build-tags=e2e ./...
	$(GOLANGCI) run --build-tags=live ./...

# Applies what can be applied mechanically. Not run by any gate — a fix that
# rewrites code should be reviewed, not slipped in by a hook.
lint-fix: tools
	$(GOLANGCI) run --fix ./...

fmt: tools
	$(GOLANGCI) fmt ./...

# One-time opt-in. Hooks live in .githooks/ so they are reviewable in the repo
# rather than hidden in each clone's .git/hooks, but git only runs them once
# core.hooksPath points there — which stays a local choice, since a repo that
# silently installed hooks on clone would be doing something users did not ask
# for.
hooks:
	git config core.hooksPath .githooks
	@echo "hooks enabled: pre-commit lints staged Go files, pre-push runs unit+e2e"

build:
	go build -ldflags "$(LDFLAGS)" -o bin/bot ./cmd/bot

# The image is built without cgo, so this must hold locally too.
release-check: tools
	CGO_ENABLED=0 go build ./...
	# golangci-lint runs vet among its linters, once per build tag. The live tag
	# matters most here: nothing else compiles it, so a refactor can break the
	# scheduled watchdog while every other gate stays green.
	$(GOLANGCI) run ./...
	$(GOLANGCI) run --build-tags=e2e ./...
	$(GOLANGCI) run --build-tags=live ./...
	go test ./... -count=1 -race
	go test -tags=e2e ./... -count=1
	@echo "release-check passed for $(VERSION) ($(COMMIT))"

tidy:
	go mod tidy
