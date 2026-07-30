.PHONY: test test-unit test-e2e test-live lint build tidy cover release-check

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

lint:
	go vet ./...
	gofmt -l cmd internal acceptance | tee /dev/stderr | (! read)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/bot ./cmd/bot

# The image is built without cgo, so this must hold locally too.
release-check:
	CGO_ENABLED=0 go build ./...
	go vet ./...
	go vet -tags=e2e ./...
	# Compile the live tier without running it. Nothing else builds this tag, so
	# a refactor can break the scheduled watchdog and every other gate stays green.
	go vet -tags=live ./...
	gofmt -l cmd internal acceptance | tee /dev/stderr | (! read)
	go test ./... -count=1 -race
	go test -tags=e2e ./... -count=1
	@echo "release-check passed for $(VERSION) ($(COMMIT))"

tidy:
	go mod tidy
