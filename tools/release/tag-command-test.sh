#!/usr/bin/env bash
# Exercise tag pushes against a local repository, never the project's origin.
set -euo pipefail

script=$(cd "$(dirname "$0")" && pwd)/tag-command.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
GOCACHE=$(go env GOCACHE)
export GOCACHE HOME=$tmp GOPROXY=off GIT_ALLOW_PROTOCOL=file GIT_CONFIG_GLOBAL=$tmp/gitconfig

cd "$tmp"
git init --bare -q origin.git
git init -q -b main checkout
cd checkout
git remote add origin ../origin.git
git config user.name Baker
git config user.email baker@example.org
mkdir -p cmd/deshi
printf 'module github.com/afrase/deshi\n\ngo 1.26.0\n' > go.mod
echo 'package deshi; func Run() {}' > deshi.go
echo 'package main; import "github.com/afrase/deshi"; func main() { deshi.Run() }' > cmd/deshi/main.go
cat > cmd/go.mod <<'MOD'
module github.com/afrase/deshi/cmd

go 1.26.0

require github.com/afrase/deshi v0.1.0
MOD
git add go.mod deshi.go cmd
git commit -qm 'cmd: add a command'
git tag -a v0.2.0 -m 'Release'
git push -q origin main v0.2.0

bash "$script" v0.2.0
git fetch -q origin --tags
command=$(git rev-parse cmd/v0.2.0)
test "$(git rev-parse "$command^")" = "$(git rev-parse HEAD)"
test "$(git diff --name-only HEAD "$command")" = cmd/go.mod
git show "$command:cmd/go.mod" | grep -Fxq 'require github.com/afrase/deshi v0.2.0'
test "$(git rev-parse HEAD)" = "$(git rev-parse main)"
test -z "$(git status --porcelain)"
test "$(git worktree list | wc -l)" -eq 1
bash "$script" v0.2.0

# Resolve both modules from the local remote, without the development workspace.
git config --global url."file://$tmp/origin.git".insteadOf https://github.com/afrase/deshi
GOMODCACHE="$tmp/mod" GOPROXY=direct GOSUMDB=off GOBIN="$tmp/bin" \
    go install -modcacherw github.com/afrase/deshi/cmd/deshi@v0.2.0
go version -m "$tmp/bin/deshi" | grep -Fq $'dep\tgithub.com/afrase/deshi\tv0.2.0'

# The same files on a different parent aren't the same release.
git commit -q --allow-empty -m 'cmd: another release'
git tag -f v0.2.0
if bash "$script" v0.2.0 2>conflict; then exit 1; fi
grep -Fq "already exists" conflict
test "$(git ls-remote origin refs/tags/cmd/v0.2.0 | cut -f1)" = "$command"

# An already matching requirement doesn't need an extra commit.
git tag v0.1.0
bash "$script" v0.1.0
git fetch -q origin refs/tags/cmd/v0.1.0:refs/tags/cmd/v0.1.0
test "$(git rev-parse cmd/v0.1.0)" = "$(git rev-parse HEAD)"
bash "$script" v0.1.0
