#!/bin/sh
set -eu

scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT

# Shared fixtures have callers in other packages' tests. Keep them in the
# test pass and let the production graph include them if a binary imports them.
"$1" list ./cmd/... ./internal/... > "$scratch/packages"
set --
while IFS= read -r pkg; do
    case "$pkg" in
        github.com/inode64/glus/internal/fakeprogram | \
        github.com/inode64/glus/internal/tui/tuitest) continue ;;
    esac
    set -- "$@" "$pkg"
done < "$scratch/packages"

# Include packages outside the executable's import graph. Tests add entry points
# and can also introduce unreachable helpers of their own.
format='{{range .Funcs}}{{.Position}}: {{println .Name}}{{end}}'
deadcode -f="$format" -filter '^github\.com/inode64/glus/(cmd|internal)/' "$@" > "$scratch/production"
deadcode -f="$format" -test -filter '^github\.com/inode64/glus(/|$)' ./... > "$scratch/tests"

awk '
    FILENAME == ARGV[1] { dead[$0] = 1; print $0, "is unreachable"; next }
    !($0 in dead) { print $0, "is reachable only with tests" }
' "$scratch/tests" "$scratch/production"
test ! -s "$scratch/production" && test ! -s "$scratch/tests"
