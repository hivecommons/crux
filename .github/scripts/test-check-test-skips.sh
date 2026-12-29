#!/usr/bin/env bash
# Exercises check-test-skips.sh with synthetic `go test -v` logs: no real Go
# toolchain or test run is used. Each case builds a log (and, where the case
# needs it, a baseline) in a scratch module directory, runs the gate, then
# asserts the exit status and the verdict it prints.
#
# The gate's job is to fail closed. In CI it normally sees green logs, so
# every failure branch (a skip without a baseline entry, a non-verbose log,
# a log with no package results, an unattributable skip, a malformed
# baseline, the stale-entry hint) would otherwise run for the first time on
# the day it matters. This test runs them on every change to the script.
#
# Usage: bash .github/scripts/test-check-test-skips.sh   (any directory)
set -uo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-test-skips.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/test-skips-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

failures=0
pass() { printf '  ok: %s\n' "$*"; }
bad() {
  printf '  FAIL: %s\n' "$*"
  failures=$((failures + 1))
}
# Here-strings, not pipes, so a grep that stops reading early cannot turn
# pipefail into a false FAIL.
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
  if [ "$want" = "$got" ]; then pass "$msg (exit $got)"; else bad "$msg (want exit $want, got $got)"; fi
}

# The gate reads the module path from go.mod and the baseline from
# .github/test-skip-baseline.txt, both relative to its working directory, so
# each case runs from a scratch module it can rewrite at will. The module
# path is deliberately not crux's: the gate must take it from go.mod, not
# assume it.
MODULE="$TMP/module"
mkdir -p "$MODULE/.github"

# scratch_module BASELINE-CONTENT ("" for an empty baseline)
scratch_module() {
  printf 'module example.com/scratch\n' >"$MODULE/go.mod"
  printf '%s' "$1" >"$MODULE/.github/test-skip-baseline.txt"
}

# run_gate CASE -- LOG...
# Runs the gate from the scratch module; stdout+stderr in $TMP/<case>.out,
# exit status in RC.
run_gate() {
  local name="$1"; shift
  [ "${1:-}" = "--" ] && shift
  (
    cd "$MODULE" && env -u GITHUB_STEP_SUMMARY bash "$SCRIPT" "$@"
  ) >"$TMP/$name.out" 2>&1
  RC=$?
  OUT="$(cat "$TMP/$name.out")"
}

# log_line PKG -> one `go test -v -cover` package summary line.
log_line() { printf 'ok  \t%s\t0.1s\tcoverage: 90.0%% of statements\n' "$1"; }

# A green package block: one passing test, one skipping test, summary last,
# exactly as `go test -v` buffers and prints it.
green_log() {
  echo '=== RUN   TestPasses'
  echo '--- PASS: TestPasses (0.00s)'
  echo '=== RUN   TestSkips'
  echo '    foo_test.go:12: not available here'
  echo '--- SKIP: TestSkips (0.00s)'
  log_line example.com/scratch/foo
}

echo "case: a log with no skips and an empty baseline"
scratch_module ''
green_log | grep -v 'SKIP' >"$TMP/noskip.log"
run_gate noskip -- "$TMP/noskip.log"
assert_exit 0 "$RC" "a skip-free log passes"
assert_contains "$OUT" "All skipped tests are accounted for" "prints the pass verdict"
assert_contains "$OUT" "skipped tests: 0" "counts zero skips"

echo "case: a skip with a baseline entry"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
green_log >"$TMP/green.log"
run_gate accounted -- "$TMP/green.log"
assert_exit 0 "$RC" "a baselined skip passes"
assert_contains "$OUT" "skipped tests: 1; accounted for by the baseline: 1" "counts the accounted skip"
assert_not_contains "$OUT" "TEST SKIP GATE FAILED" "no failure banner"

echo "case: a skip with no baseline entry"
scratch_module ''
run_gate unaccounted -- "$TMP/green.log"
assert_exit 1 "$RC" "an unbaselined skip fails"
assert_contains "$OUT" "TEST SKIP GATE FAILED" "prints the failure banner"
assert_contains "$OUT" "TestSkips example.com/scratch/foo" "names the test and its package"
assert_contains "$OUT" "TestSkips example.com/scratch/foo # <why this skip is acceptable>" "prints the exact baseline line to add"

echo "case: a subtest skip keys as the parent test"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
TestPartial example.com/scratch/foo # scratch: one arm skips
'
{
  echo '=== RUN   TestPasses'
  echo '--- PASS: TestPasses (0.00s)'
  echo '=== RUN   TestSkips'
  echo '--- SKIP: TestSkips (0.00s)'
  echo '=== RUN   TestPartial'
  echo '=== RUN   TestPartial/arm_b'
  echo '    --- SKIP: TestPartial/arm_b (0.00s)'
  echo '--- PASS: TestPartial (0.00s)'
  log_line example.com/scratch/foo
} >"$TMP/subtest.log"
run_gate subtest -- "$TMP/subtest.log"
assert_exit 0 "$RC" "a parent-keyed subtest skip passes"
assert_contains "$OUT" "skipped tests: 2" "the subtest skip is counted"

echo "case: a subtest skip without a baseline entry for the parent fails"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
run_gate subtest-unaccounted -- "$TMP/subtest.log"
assert_exit 1 "$RC" "the parent test is reported, not the subtest path"
assert_contains "$OUT" "TestPartial example.com/scratch/foo" "names the parent test"
assert_not_contains "$OUT" "TestPartial/arm_b" "no subtest path in the report"

echo "case: a stale baseline entry is a hint, not a failure"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
TestGone example.com/scratch/foo # scratch: fixed long ago
'
run_gate stale -- "$TMP/green.log"
assert_exit 0 "$RC" "a stale entry does not fail the gate"
assert_contains "$OUT" "no longer skip (cleanup hint, not a failure)" "prints the hint heading"
assert_contains "$OUT" "TestGone example.com/scratch/foo" "names the stale entry"
assert_contains "$OUT" "skipped tests: 1; accounted for by the baseline: 1" "stale entries are not counted as skips"

echo "case: a new skip fails even alongside a stale entry"
scratch_module 'TestGone example.com/scratch/foo # scratch: fixed long ago
'
run_gate stale-and-new -- "$TMP/green.log"
assert_exit 1 "$RC" "the new skip still fails"
assert_contains "$OUT" "TestSkips example.com/scratch/foo" "the new skip is reported"
assert_contains "$OUT" "TestGone example.com/scratch/foo" "the stale hint is reported too"

echo "case: the same test name in two packages is two entries"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
{
  green_log
  echo '=== RUN   TestSkips'
  echo '--- SKIP: TestSkips (0.00s)'
} | { cat; log_line example.com/scratch/bar; } >"$TMP/twopkgs.log"
run_gate twopkgs -- "$TMP/twopkgs.log"
assert_exit 1 "$RC" "the second package's skip is a separate entry"
assert_contains "$OUT" "TestSkips example.com/scratch/bar" "names the unaccounted package"

echo "case: raw stdout lines cannot misattribute a skip"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
{
  echo '=== RUN   TestSkips'
  echo '--- SKIP: TestSkips (0.00s)'
  echo 'ok bogus/package printed by a test to raw stdout'
  echo 'FAIL also-not-a-package'
  log_line example.com/scratch/foo
} >"$TMP/rawstdout.log"
run_gate rawstdout -- "$TMP/rawstdout.log"
assert_exit 0 "$RC" "a skip survives bogus summary-shaped stdout lines"
assert_contains "$OUT" "skipped tests: 1; accounted for by the baseline: 1" "attributed to the real package"

echo "case: a skip before a foreign package summary stays with the module package"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
{
  echo '=== RUN   TestSkips'
  echo '--- SKIP: TestSkips (0.00s)'
  log_line example.com/other/module
  log_line example.com/scratch/foo
} >"$TMP/foreign.log"
run_gate foreign -- "$TMP/foreign.log"
assert_exit 0 "$RC" "foreign summaries do not swallow the attribution"

echo "case: the same skip in two logs is counted once, a skip in either log counts"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
TestOnlyRest example.com/scratch/foo # scratch: rest-lane-only skip
'
green_log >"$TMP/log-a.log"
{
  echo '=== RUN   TestOnlyRest'
  echo '--- SKIP: TestOnlyRest (0.00s)'
  log_line example.com/scratch/foo
} >"$TMP/log-b.log"
run_gate union -- "$TMP/log-a.log" "$TMP/log-b.log"
assert_exit 0 "$RC" "the union of both lanes' skips is accounted"
assert_contains "$OUT" "skipped tests: 2" "deduplicated across logs"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
run_gate union-missing -- "$TMP/log-a.log" "$TMP/log-b.log"
assert_exit 1 "$RC" "a skip present in only one log still needs an entry"

echo "case: a log that is not verbose fails closed"
{
  echo '--- SKIP: TestSkips (0.00s)'
  log_line example.com/scratch/foo
} >"$TMP/nonverbose.log"
run_gate nonverbose -- "$TMP/nonverbose.log"
assert_exit 1 "$RC" "a log without === RUN lines fails"
assert_contains "$OUT" "was -v passed to go test?" "names the missing flag"

echo "case: a log with no module package results fails closed"
{
  echo '=== RUN   TestSkips'
  echo '--- SKIP: TestSkips (0.00s)'
  log_line example.com/other/module
} >"$TMP/nopkgs.log"
run_gate nopkgs -- "$TMP/nopkgs.log"
assert_exit 1 "$RC" "a log with no module results fails"
assert_contains "$OUT" "no package results parsed" "names the cause"

echo "case: SKIP lines no summary ever follows fail closed"
{
  green_log
  echo '=== RUN   TestDangling'
  echo '--- SKIP: TestDangling (0.00s)'
} >"$TMP/dangling.log"
run_gate dangling -- "$TMP/dangling.log"
assert_exit 1 "$RC" "an unattributable skip fails"
assert_contains "$OUT" "could not be attributed to a package" "names the cause"
assert_contains "$OUT" "could not attribute skip: TestDangling" "names the test on stderr"

echo "case: a failing package summary still attributes its skips"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
{
  echo '=== RUN   TestSkips'
  echo '--- SKIP: TestSkips (0.00s)'
  printf 'FAIL\texample.com/scratch/foo\t5.0s\n'
} >"$TMP/failpkg.log"
run_gate failpkg -- "$TMP/failpkg.log"
assert_exit 0 "$RC" "the skip is attributed via the FAIL summary"
assert_contains "$OUT" "skipped tests: 1; accounted for by the baseline: 1" "counted from a FAIL block"

echo "case: argument and input validation"
run_gate noargs --
assert_exit 2 "$RC" "no arguments is a usage error"
assert_contains "$OUT" "usage:" "prints usage"
: >"$TMP/empty.log"
run_gate empty -- "$TMP/empty.log"
assert_exit 1 "$RC" "an empty log fails"
assert_contains "$OUT" "::error::" "empty log is reported as a workflow error"
run_gate absent -- "$TMP/does-not-exist.log"
assert_exit 1 "$RC" "a missing log fails"

echo "case: baseline validation"
scratch_module 'TestSkips example.com/scratch/foo
'
run_gate nojust -- "$TMP/green.log"
assert_exit 2 "$RC" "an entry without a justification is malformed"
assert_contains "$OUT" "malformed entry" "names the malformed line"
scratch_module 'TestSkips example.com/other/module # foreign
'
run_gate foreignpkg -- "$TMP/green.log"
assert_exit 2 "$RC" "an entry for a foreign package is malformed"
assert_contains "$OUT" "not a package of this module" "names the package"
scratch_module 'TestSkips example.com/scratch/foo # one
TestSkips example.com/scratch/foo # two
'
run_gate dupe -- "$TMP/green.log"
assert_exit 2 "$RC" "a duplicate entry is malformed"
assert_contains "$OUT" "duplicate entry" "names the duplicate"
scratch_module 'TestSkips/sub example.com/scratch/foo # subtest path
'
run_gate subpath -- "$TMP/green.log"
assert_exit 2 "$RC" "a subtest path in an entry is malformed"
assert_contains "$OUT" "not a subtest path" "names the entry"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
printf 'module example.com/scratch\n' >"$MODULE/go.mod"
rm "$MODULE/.github/test-skip-baseline.txt"
run_gate nobaseline -- "$TMP/green.log"
assert_exit 2 "$RC" "a missing baseline is a usage error"
assert_contains "$OUT" "baseline .github/test-skip-baseline.txt not found" "names the baseline"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
rm "$MODULE/go.mod"
run_gate nomod -- "$TMP/green.log"
assert_exit 2 "$RC" "a missing go.mod is a usage error"
assert_contains "$OUT" "cannot read the module path" "names the cause"

echo "case: a platform baseline excuses skips on that platform only"
scratch_module 'TestLinuxOnly example.com/scratch/foo # scratch: skips on linux only
'
printf 'TestSkips example.com/scratch/foo # scratch: skips on darwin only\n' \
  >"$MODULE/.github/test-skip-baseline-darwin.txt"
GOOS=darwin run_gate platform -- "$TMP/green.log"
assert_exit 0 "$RC" "the darwin run reads the darwin baseline"
assert_not_contains "$OUT" "TestLinuxOnly" "a shared entry that does not skip on darwin is not hinted as stale"
run_gate platform-linux -- "$TMP/green.log"
assert_exit 1 "$RC" "a darwin entry does not excuse the same skip on Linux"
green_log | grep -v 'SKIP' >"$TMP/noskip.log"
GOOS=darwin run_gate platform-stale -- "$TMP/noskip.log"
assert_contains "$OUT" "remove its line from .github/test-skip-baseline-darwin.txt" "a stale darwin entry is hinted against its own file"
rm "$MODULE/.github/test-skip-baseline-darwin.txt"
GOOS=darwin run_gate platform-nobaseline -- "$TMP/green.log"
assert_exit 2 "$RC" "a missing darwin baseline is a usage error"

echo "case: scratch files are removed on exit"
scratch_module 'TestSkips example.com/scratch/foo # scratch: fixture skip
'
run_gate cleanup -- "$TMP/green.log"
if [ ! -e "$MODULE/test-skip-run.txt" ] && [ ! -e "$MODULE/test-skip-base.txt" ] && [ ! -e "$MODULE/test-skip-hint.txt" ]; then pass "scratch files removed on exit"; else bad "scratch files left behind: $(ls -A "$MODULE")"; fi

echo "case: GITHUB_STEP_SUMMARY receives the report"
scratch_module ''
SUMMARY="$TMP/summary.md"
: >"$SUMMARY"
(cd "$MODULE" && env GITHUB_STEP_SUMMARY="$SUMMARY" bash "$SCRIPT" "$TMP/noskip.log") >/dev/null 2>&1
assert_contains "$(cat "$SUMMARY")" "## Test skip accounting" "report heading written to the step summary"
scratch_module ''
(cd "$MODULE" && env GITHUB_STEP_SUMMARY="$SUMMARY" bash "$SCRIPT" "$TMP/green.log") >/dev/null 2>&1
assert_contains "$(cat "$SUMMARY")" "Tests that skip without a baseline entry" "failure section written to the step summary"
assert_contains "$(cat "$SUMMARY")" "TestSkips example.com/scratch/foo" "unaccounted skip named in the step summary"

echo
if [ "$failures" -eq 0 ]; then
  echo "check-test-skips tests: all passed"
  exit 0
fi
echo "check-test-skips tests: $failures failure(s)"
exit 1
