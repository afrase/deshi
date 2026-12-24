# golangci-lint and govulncheck, pinned in their own module so this
# module's go.mod lists only what the code needs.
TOOL := go tool -modfile=tools/lint/go.mod

.PHONY: build vet cross test lint vuln check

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

check: build vet cross lint vuln test
