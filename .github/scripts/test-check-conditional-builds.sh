#!/usr/bin/env bash
# Exercises check-conditional-builds.sh against synthetic module trees. It uses
# the real `go list`, which is what decides the files each build compiles.
# Usage: bash .github/scripts/test-check-conditional-builds.sh   (any directory)
set -uo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-conditional-builds.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/cond-builds-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

failures=0
pass() { printf '  ok: %s\n' "$*"; }
bad() { printf '  FAIL: %s\n' "$*"; failures=$((failures + 1)); }
check() { # want-exit msg needle
  if [ "$1" = "$rc" ]; then pass "$2 (exit $rc)"; else bad "$2 (want $1, got $rc): $out"; fi
  if [ -n "${3:-}" ]; then
    if grep -qF -- "$3" <<<"$out"; then pass "$2: output"; else bad "$2: missing '$3'"; fi
  fi
}
# run <case-name> <baseline-text> <file>...  (file = "path|first line")
run() {
  local d="$TMP/$1"; shift
  local base="$1"; shift
  mkdir -p "$d/.github"
  printf 'module example.com/scratch\n' >"$d/go.mod"
  printf '%s\n' "$base" >"$d/.github/conditional-build-baseline.txt"
  local spec
  for spec in "$@"; do
    mkdir -p "$d/$(dirname "${spec%%|*}")"
    printf '%s\n\npackage p\n' "${spec#*|}" >"$d/${spec%%|*}"
  done
  out="$(cd "$d" && bash "$SCRIPT" 2>&1)"; rc=$?
}

run linux "" "a_linux.go|//go:build linux" "b_amd64.go|//go:build linux && cgo" "c.go|//go:build !libghostty" "plain.go|// none"
check 0 "files the Linux build compiles need no entry"

run darwin "" "plain.go|// none" "x_darwin.go|// by suffix" "y_darwin_arm64.go|// by suffix" "a_other.go|//go:build !linux"
check 0 "files the darwin build compiles need no entry"

run windows "" "plain.go|// none" "x_windows.go|// by suffix"
check 1 "a file no scored build compiles fails" "x_windows.go"

run arch "" "plain.go|// none" "x_darwin_amd64.go|// no lane runs darwin/amd64" "y_arm64.go|// darwin/arm64 compiles it"
check 1 "a darwin/amd64 file fails" "x_darwin_amd64.go"
if grep -qF y_arm64.go <<<"$out"; then bad "y_arm64.go compiles on the macOS runner"; else pass "an arm64 file is scored by the darwin lane"; fi

run tagged "" "plain.go|// none" "agent/sessionbackend/g.go|//go:build libghostty"
check 0 "a libghostty file in a package that lane tests is scored"

run tagged-outside "" "plain.go|// none" "other/g.go|//go:build libghostty" "other/p.go|// none"
check 1 "a libghostty file outside that lane's packages fails" "other/g.go"

run ignored "" "plain.go|// none" "testdata/x_windows.go|// none" "_skip/x_windows.go|// none"
check 0 "files the go tool ignores are not accounted"

run baselined "x_windows.go # no windows lane" "plain.go|// none" "x_windows.go|// by suffix"
check 0 "baselined unscored file passes"

run stale "gone.go # was removed" "plain.go|// none"
check 0 "stale entry is a hint, not a failure" "hint: baseline entry gone.go"

run scored-now "a_other.go # before the darwin lane was scored" "plain.go|// none" "a_other.go|//go:build !linux"
check 0 "an entry for a scored file is a hint" "a_other.go is scored now"

run nojust "x_windows.go" "x_windows.go|// by suffix"
check 2 "baseline line without justification is malformed"

run broken "" "plain.go|// none"
printf 'package q\n' >"$TMP/broken/q.go"
out="$(cd "$TMP/broken" && bash "$SCRIPT" 2>&1)"; rc=$?
check 2 "a go list failure fails closed" "go list failed"

d="$TMP/nobaseline"; mkdir -p "$d"
out="$(cd "$d" && bash "$SCRIPT" 2>&1)"; rc=$?
check 2 "missing baseline is a usage error"

[ "$failures" -eq 0 ] || { echo "$failures failure(s)"; exit 1; }
echo "all conditional-build gate cases passed"
