# golangci-lint and govulncheck, pinned in their own module so this
# module's go.mod lists only what the code needs.
TOOL := go tool -modfile=tools/lint/go.mod

.PHONY: build vet cross test lint vuln check tui tui-test tui-lint tui-vuln

build:
	go build ./...

vet:
	go vet ./...

# macOS and Linux are the systems it runs on.
cross:
	GOOS=darwin go build ./...
	GOOS=darwin go vet ./...
	GOOS=linux go build ./...
	GOOS=linux go vet ./...

# A new order each run: a test that passes only after another shows
# (the output has the seed).
test:
	go test -race -shuffle=on ./...

# Built for this machine first, then run once for each system's files.
lint:
	go build -modfile=tools/lint/go.mod -o bin/golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint
	GOOS=darwin bin/golangci-lint run ./...
	GOOS=linux bin/golangci-lint run ./...

vuln:
	$(TOOL) govulncheck ./...

# The terminal UI is a module of its own, so that what it needs stays out of
# this one. ./... above doesn't reach it.
tui:
	go build -C tui -o ../bin/deshi-tui ./cmd/deshi-tui

tui-test:
	go vet -C tui ./...
	go test -C tui -race -shuffle=on ./...

tui-lint:
	go build -modfile=tools/lint/go.mod -o bin/golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint
	cd tui && GOOS=darwin ../bin/golangci-lint run ./...
	cd tui && GOOS=linux ../bin/golangci-lint run ./...

tui-vuln:
	cd tui && go tool -modfile=../tools/lint/go.mod govulncheck ./...

check: build vet cross lint vuln test tui tui-lint tui-vuln tui-test
