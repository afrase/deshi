#!/usr/bin/env bash
# Run from the library tag with all tags fetched. Only push the command tag.
set -euo pipefail

version=${1:?expected a release version}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
release=$(git rev-parse "refs/tags/$version^{commit}")
test "$(git rev-parse HEAD)" = "$release"
ref="refs/tags/cmd/$version"

# Keep GoReleaser on the original, clean library checkout.
work=$(mktemp -d)
git worktree add --detach "$work" "$release"
trap 'git worktree remove --force "$work"' EXIT
go mod edit -C "$work/cmd" -require="github.com/afrase/deshi@$version"
git -C "$work" add cmd/go.mod
tree=$(git -C "$work" write-tree)

# Publishing from the UI can trigger both release events. Compare trees and
# parents rather than commit IDs, since commit timestamps vary between runs.
if git show-ref --verify --quiet "$ref"; then
    existing=$(git rev-parse "$ref^{commit}")
    if [[ $(git rev-parse "$existing^{tree}") == "$tree" ]] &&
        [[ $existing == "$release" || $(git show -s --format=%P "$existing") == "$release" ]]; then
        exit 0
    fi
    echo "::error::cmd/$version already exists and does not match $version" >&2
    exit 1
fi

commit=$release
if [[ $tree != "$(git rev-parse "$release^{tree}")" ]]; then
    commit=$(git -c user.name='github-actions[bot]' \
        -c user.email='41898282+github-actions[bot]@users.noreply.github.com' \
        commit-tree "$tree" -p "$release" -m "cmd: use Deshi $version")
fi

# checkout doesn't persist credentials. Use the job token only for this push.
git -c credential.helper= -c 'credential.helper=!gh auth git-credential' \
    push origin "$commit:$ref"
