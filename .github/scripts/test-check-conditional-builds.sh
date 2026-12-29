#!/usr/bin/env bash
# Exercises check-conditional-builds.sh against synthetic module trees.
# Usage: bash .github/scripts/test-check-conditional-builds.sh   (any directory)
set -uo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-conditional-builds.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/cond-builds-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

failures=0
pass() { printf '  ok: %s\n' "$*"; }
bad() { printf '  FAIL: %s\n' "$*"; failures=$((failures + 1)); }
check() { # want-exit msg needle
  if [ "$1" = "$rc" ]; then pass "$2 (exit $rc)"; else bad "$2 (want $1, got $rc)"; fi
  if [ -n "${3:-}" ]; then
    if grep -qF -- "$3" <<<"$out"; then pass "$2: output"; else bad "$2: missing '$3'"; fi
  fi
}
# run <case-name> <baseline-text> <file>...  (file = "path|first line")
run() {
  local d="$TMP/$1"; shift
  local base="$1"; shift
  mkdir -p "$d/.github"
  printf '%s\n' "$base" >"$d/.github/conditional-build-baseline.txt"
  local spec
  for spec in "$@"; do
    mkdir -p "$d/$(dirname "${spec%%|*}")"
    printf '%s\npackage p\n' "${spec#*|}" >"$d/${spec%%|*}"
  done
  out="$(cd "$d" && bash "$SCRIPT" 2>&1)"; rc=$?
}

run linux "" "a_linux.go|//go:build linux" "b.go|//go:build linux || darwin" "c.go|//go:build !libghostty" "d.go|//go:build libghostty" "plain.go|// none"
check 0 "files that compile in a scored build need no entry"

run other "" "a_other.go|//go:build !linux"
check 1 "unbaselined !linux file fails" "a_other.go"

run darwin "" "x_darwin.go|// darwin only by suffix"
check 1 "unbaselined darwin-suffix file fails" "x_darwin.go"

run baselined "a_other.go # no darwin log is scored" "a_other.go|//go:build !linux"
check 0 "baselined unscored file passes"

run stale "gone.go # was removed" "a_linux.go|//go:build linux"
check 0 "stale entry is a hint, not a failure" "hint: baseline entry gone.go"

run nojust "a_other.go" "a_other.go|//go:build !linux"
check 2 "baseline line without justification is malformed"

d="$TMP/nobaseline"; mkdir -p "$d"
out="$(cd "$d" && bash "$SCRIPT" 2>&1)"; rc=$?
check 2 "missing baseline is a usage error"

[ "$failures" -eq 0 ] || { echo "$failures failure(s)"; exit 1; }
echo "all conditional-build gate cases passed"
