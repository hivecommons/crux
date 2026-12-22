#!/usr/bin/env bash
# Exercises check-neutral-vocabulary.sh against synthetic files: each case
# writes throwaway .go files, runs the gate on them (explicit-argument mode,
# and discovery mode against a synthetic mechanism layout), and asserts the
# exit status and the message it prints.
#
# On the real tree the gate only ever passes, so every failure branch
# (banned word in an identifier, in a string constant, in a compound name,
# case-insensitivity, comment and module-path exemptions, test-file and
# out-of-scope exemptions, discovery) would otherwise run for the first
# time on the day it matters.
#
# Usage: bash .github/scripts/test-check-neutral-vocabulary.sh
#   (from anywhere; the gate itself must run from the module root, so the
#   cases cd into throwaway trees first)
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${ROOT}/.github/scripts/check-neutral-vocabulary.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/neutral-vocabulary-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

failures=0
pass() { printf '  ok: %s\n' "$*"; }
bad() {
  printf '  FAIL: %s\n' "$*"
  failures=$((failures + 1))
}
assert_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if grep -qF -- "$needle" <<<"$haystack"; then pass "$msg"; else bad "$msg (missing: $needle)"; fi
}
assert_not_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if grep -qF -- "$needle" <<<"$haystack"; then bad "$msg (unexpected: $needle)"; else pass "$msg"; fi
}
assert_exit() {
  local want="$1" got="$2" msg="$3"
  if [ "$want" = "$got" ]; then pass "$msg (exit $got)"; else bad "$msg (want exit $want, got exit $got)"; fi
}

out="" rc=0
run() { # run <args...> from $case_dir
  out="$(cd "$case_dir" && bash "$SCRIPT" "$@" 2>&1)" && rc=0 || rc=$?
}

echo "case: clean file passes"
case_dir="$TMP/clean"; mkdir -p "$case_dir"
cat >"$case_dir/clean.go" <<'EOF'
package audit

// A comment mentioning hivecommons/hive#1 is fine.
const Neutral = "plain"

type Record struct{ Name string }
EOF
run clean.go
assert_exit 0 "$rc" "clean file passes"
assert_contains "$out" "neutral vocabulary: ok (1 files scanned)" "prints the ok line"

echo "case: banned word in an identifier fails"
case_dir="$TMP/ident"; mkdir -p "$case_dir"
cat >"$case_dir/ident.go" <<'EOF'
package audit

func KickOff() {}
EOF
run ident.go
assert_exit 1 "$rc" "compound identifier hit fails"
assert_contains "$out" "ident.go:3: banned vocabulary: func KickOff() {}" "names the file, line and text"

echo "case: banned word in a string constant fails (case-insensitive)"
case_dir="$TMP/string"; mkdir -p "$case_dir"
cat >"$case_dir/string.go" <<'EOF'
package audit

const Greeting = "welcome, HIVE"
EOF
run string.go
assert_exit 1 "$rc" "string-constant hit fails"
assert_contains "$out" "string.go:3: banned vocabulary" "names the line"

echo "case: banned word in a struct field fails"
case_dir="$TMP/field"; mkdir -p "$case_dir"
cat >"$case_dir/field.go" <<'EOF'
package audit

type Record struct {
	StageManager string
}
EOF
run field.go
assert_exit 1 "$rc" "field-name hit fails"
assert_contains "$out" "field.go:4: banned vocabulary" "names the line"

echo "case: comment lines and module-path lines are exempt"
case_dir="$TMP/exempt"; mkdir -p "$case_dir"
cat >"$case_dir/exempt.go" <<'EOF'
package audit

// hive deleted the kick, so hivecommons/hive#2 tracks it, and the stage
// notes live at https://hive.example.invalid/thing.
import _ "github.com/hivecommons/crux/audit"

const Path = "github.com/hivecommons/crux/audit"
EOF
run exempt.go
assert_exit 0 "$rc" "comment lines and module-path lines pass"
assert_contains "$out" "neutral vocabulary: ok (1 files scanned)" "prints the ok line"

echo "case: an inline comment on a code line is still scanned"
case_dir="$TMP/inline"; mkdir -p "$case_dir"
cat >"$case_dir/inline.go" <<'EOF'
package audit

const Neutral = "plain" // but this lane word is on a code line
EOF
run inline.go
assert_exit 1 "$rc" "inline-comment hit fails"
assert_contains "$out" "inline.go:3: banned vocabulary" "names the line"

echo "case: missing file is a usage error"
case_dir="$TMP/missing"; mkdir -p "$case_dir"
run nope.go
assert_exit 2 "$rc" "missing file exits 2"
assert_contains "$out" "file not found: nope.go" "names the file"

echo "case: discovery mode scans the mechanism layout; test files and the rest of sandbox are exempt"
case_dir="$TMP/discovery"
mkdir -p "$case_dir/effectledger" "$case_dir/audit" "$case_dir/gate" "$case_dir/examples/effectdemo" "$case_dir/sandbox"
printf 'package effectledger\n' >"$case_dir/effectledger/a.go"
printf 'package audit\n' >"$case_dir/audit/a.go"
printf 'package gate\n' >"$case_dir/gate/a.go"
printf 'package main\n' >"$case_dir/examples/effectdemo/main.go"
printf 'package sandbox\n\nvar Profile = 1\n' >"$case_dir/sandbox/profile.go"
# A banned word in a _test.go file, and one in sandbox outside profile.go,
# are both out of scope: only the shipped mechanism surface is scanned.
printf 'package effectledger\n\nvar kicked = "kick"\n' >"$case_dir/effectledger/a_test.go"
printf 'package sandbox\n\nvar Other = "kick"\n' >"$case_dir/sandbox/other.go"
run
assert_exit 0 "$rc" "out-of-scope words do not fail discovery"
assert_contains "$out" "neutral vocabulary: ok (5 files scanned)" "counts the five discovered files"

printf 'package sandbox\n\nvar HiveConfig = 1\n' >>"$case_dir/sandbox/profile.go"
run
assert_exit 1 "$rc" "a banned word in sandbox/profile.go fails discovery"
assert_contains "$out" "sandbox/profile.go:6: banned vocabulary" "names the offending file and line"
assert_not_contains "$out" "a_test.go" "test files are not named"
assert_not_contains "$out" "sandbox/other.go" "out-of-scope sandbox files are not named"

echo "case: the real tree passes"
out="$(cd "$ROOT" && bash "$SCRIPT" 2>&1)" && rc=0 || rc=$?
assert_exit 0 "$rc" "the shipped mechanism surface is clean"
assert_contains "$out" "neutral vocabulary: ok" "prints the ok line"

if [ "$failures" -ne 0 ]; then
  echo "test-check-neutral-vocabulary.sh: ${failures} failure(s)" >&2
  exit 1
fi
echo "test-check-neutral-vocabulary.sh: all cases passed"
