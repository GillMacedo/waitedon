#!/bin/sh
# Builds waitedon from the Go files next to this script and runs it with the
# given arguments. It needs Go 1.22 or newer and nothing else: no network,
# no dependencies. The plugin folder has no go.mod, so this script copies the
# source to a temporary folder and gives it one, with the same module path
# the repository uses, so the imports of the internal packages resolve.
set -eu
dir=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/waitedon.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/src"
cp -R "$dir"/. "$tmp/src/"
printf 'module github.com/GillMacedo/waitedon/plugin/scripts\n\ngo 1.22\n' > "$tmp/src/go.mod"
(cd "$tmp/src" && GOFLAGS= GOWORK=off go build -o "$tmp/waitedon" .)
set +e
"$tmp/waitedon" "$@"
code=$?
exit $code
