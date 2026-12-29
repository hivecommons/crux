#!/usr/bin/env bash
# check-test-skips.sh — skip-accounting gate for the Crux test lanes (crux#248).
#
# CI treats a skipped test exactly like a passing one: a package whose tests
# skip still reports `ok ... coverage: NN.N%`, so the coverage floors stay
# green while the test asserts nothing. This gate makes silence loud: every
# test that skips in a gated `go test -v` log must have an entry in the
# checked-in baseline, and every baseline entry carries a written
# justification.
#
#   - a skip with no baseline entry FAILS the gate: fix the skip (preferred)
#     or add a baseline line saying why the skip is acceptable;
#   - a baseline entry that no longer skips is reported as a cleanup hint but
#     does not fail — coverage coming back is good news, and a skip that
#     comes and goes with runner capabilities must not flap the lane. The
#     asymmetry is deliberate: new silence is a regression, lost silence is
#     an invitation to shrink the baseline;
#   - the gate fails closed on logs it cannot parse: a log that is not
#     verbose (no `=== RUN` lines — dropping -v from ci.yml would otherwise
#     disarm the gate silently), a log with no package results, and SKIP
#     lines that cannot be attributed to a package all fail.
#
# SKIP lines are attributed to the package whose `ok`/`FAIL`/`?` summary line
# follows them: `go test` buffers each package's verbose output and prints it
# contiguously, summary last. Subtest skips (`    --- SKIP: TestFoo/sub`)
# count as the parent test — the entry records that TestFoo skipped, wholly
# or in part, and the justification names the arm — because subtest names can
# embed per-run data and must not become baseline keys. Only summary lines
# naming a package of this module attribute anything, so a test printing
# `ok something` to raw stdout cannot misattribute skips.
#
# Baseline format (.github/test-skip-baseline.txt), one entry per line:
#   <TestName> <import-path> # <justification>
# Blank lines and whole-line # comments are ignored; the ` # ` justification
# is required. TestName is the top-level test function name (no subtest
# path). Entries are kept sorted (LC_ALL=C, by name) so baseline diffs read.
#
# Another platform's lanes are checked by a separate run with GOOS set to it
# (crux#453). That run also reads .github/test-skip-baseline-<GOOS>.txt, same
# format, for the tests that skip only there, so such an entry never excuses
# the same skip on Linux. Its cleanup hints name that file only: a shared
# entry that does not skip on that platform is not stale.
#
# Usage: [GOOS=darwin] .github/scripts/check-test-skips.sh <go-test-log>...
#   Run from the module root. Each log is the combined stdout+stderr of one
#   `go test -v -cover ...` lane invocation (the rest, agent and
#   libghostty-tagged lanes each produce one; a skip in any counts).
#   Writes a report to $GITHUB_STEP_SUMMARY when set. Exit 0 = every skip
#   accounted for, 1 = gate failed or a log cannot be parsed, 2 = usage or
#   malformed baseline.
set -euo pipefail

[ "$#" -ge 1 ] || { echo "usage: $0 <go-test-log>..." >&2; exit 2; }
for f in "$@"; do
  [ -s "$f" ] || { echo "::error::$f is missing or empty" >&2; exit 1; }
done

BASELINE=".github/test-skip-baseline.txt"
[ -f "$BASELINE" ] || { echo "::error::baseline $BASELINE not found" >&2; exit 2; }
BASELINES=("$BASELINE")
# The file whose entries the cleanup hint is about.
HINT_BASELINE="$BASELINE"
PLATFORM=""
if [ -n "${GOOS:-}" ] && [ "$GOOS" != linux ]; then
  PLATFORM=" ($GOOS)"
  HINT_BASELINE=".github/test-skip-baseline-$GOOS.txt"
  [ -f "$HINT_BASELINE" ] || { echo "::error::baseline $HINT_BASELINE not found" >&2; exit 2; }
  BASELINES+=("$HINT_BASELINE")
fi

# The module path, straight from go.mod: summary lines are only trusted when
# they name a package of this module. Reading go.mod (not `go list -m`) keeps
# the gate free of a toolchain dependency.
MODULE="$(awk '$1 == "module" { print $2; exit }' go.mod 2>/dev/null)" || true
[ -n "$MODULE" ] || { echo "::error::cannot read the module path from go.mod (run from the module root)" >&2; exit 2; }

# Scratch files in the working directory (the module root in CI); removed on
# exit so a local run leaves the tree clean.
trap 'rm -f test-skip-run.txt test-skip-base.txt test-skip-hint.txt' EXIT

# Validate the baseline up front and reduce it to "name\tpkg" keys: a typo
# must not silently un-account a skip (or account one twice).
if ! awk -v module="$MODULE" -v hint="$HINT_BASELINE" '
  BEGIN { printf "" > "test-skip-hint.txt" }
  /^[[:space:]]*(#|$)/ { next }
  NF < 4 || $3 != "#" {
    printf "%s:%d: malformed entry (want \"<TestName> <import-path> # <justification>\"): %s\n", FILENAME, FNR, $0 > "/dev/stderr"
    bad = 1; next
  }
  {
    name = $1; pkg = $2
    if (name !~ /^[A-Za-z0-9_]+$/) {
      printf "%s:%d: bad test name \"%s\" (key the top-level test function, not a subtest path): %s\n", FILENAME, FNR, name, $0 > "/dev/stderr"
      bad = 1; next
    }
    if (pkg != module && index(pkg, module "/") != 1) {
      printf "%s:%d: %s is not a package of this module\n", FILENAME, FNR, pkg > "/dev/stderr"; bad = 1; next
    }
    key = name "\t" pkg
    if (seen[key]++) { printf "%s:%d: duplicate entry for %s %s\n", FILENAME, FNR, name, pkg > "/dev/stderr"; bad = 1; next }
    print key
    if (FILENAME == hint) print key > "test-skip-hint.txt"
  }
  END { exit bad }
' "${BASELINES[@]}" > test-skip-base.txt; then
  echo "::error::${BASELINES[*]} is malformed (expected \"<TestName> <import-path> # <justification>\" per line)" >&2
  exit 2
fi
LC_ALL=C sort -u test-skip-base.txt -o test-skip-base.txt
LC_ALL=C sort -u test-skip-hint.txt -o test-skip-hint.txt

# One awk pass per log (a pending buffer must not leak across file
# boundaries). Exit codes carry the fail-closed verdicts; stdout carries the
# "name\tpkg" keys. awk exit 3/4/5 are translated below.
: > test-skip-run.txt
for f in "$@"; do
  set +e
  awk -v module="$MODULE" '
    function flush(pkg,   t) {
      for (t in pending) { print t "\t" pkg; delete pending[t] }
    }
    /^ *=== RUN / { verbose = 1; next }
    /^ *--- SKIP: / {
      s = $0
      sub(/^ *--- SKIP: /, "", s)
      sub(/ \([^(]*\)$/, "", s)   # the trailing (duration) group
      sub(/\/.*/, "", s)          # subtest path -> parent test name
      if (s != "") pending[s] = 1
      next
    }
    $1 == "ok" || $1 == "FAIL" || $1 == "?" {
      pkg = $2
      if (pkg == module || index(pkg, module "/") == 1) { flush(pkg); pkgs++ }
      next
    }
    END {
      if (!verbose) exit 3
      if (pkgs == 0) exit 4
      for (t in pending) { printf "could not attribute skip: %s\n", t > "/dev/stderr"; lost = 1 }
      if (lost) exit 5
    }
  ' "$f" >> test-skip-run.txt
  rc=$?
  set -e
  case "$rc" in
    0) ;;
    3) echo "::error::$f is not a verbose go test log (no === RUN lines) — was -v passed to go test? Without it this gate cannot see skips." >&2; exit 1 ;;
    4) echo "::error::no package results parsed from $f" >&2; exit 1 ;;
    5) echo "::error::SKIP lines in $f could not be attributed to a package" >&2; exit 1 ;;
    *) echo "::error::awk failed on $f (exit $rc)" >&2; exit 1 ;;
  esac
done
LC_ALL=C sort -u test-skip-run.txt -o test-skip-run.txt

# New skips (in a log, not in the baseline) fail; stale entries (in the
# baseline, no longer skipping) only report.
NEW_SKIPS="$(comm -23 test-skip-run.txt test-skip-base.txt)"
STALE="$(comm -13 test-skip-run.txt test-skip-hint.txt)"
TOTAL="$(wc -l < test-skip-run.txt)"
NEW_COUNT="$(printf '%s' "$NEW_SKIPS" | grep -c . || true)"
ACCOUNTED=$((TOTAL - NEW_COUNT))

REPORT="skipped tests: ${TOTAL}; accounted for by the baseline: ${ACCOUNTED}"
{
  echo "## Test skip accounting${PLATFORM}"
  echo ""
  echo "${REPORT}"
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"

if [ -n "$STALE" ]; then
  {
    echo ""
    echo "### Baseline entries that no longer skip (cleanup hint, not a failure)"
    echo ""
    printf '%s\n' "$STALE" | while IFS=$'\t' read -r name pkg; do
      echo "- ${name} ${pkg} — remove its line from ${HINT_BASELINE}"
    done
  } | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
fi

if [ -n "$NEW_SKIPS" ]; then
  {
    echo ""
    echo "### Tests that skip without a baseline entry"
    echo ""
    printf '%s\n' "$NEW_SKIPS" | while IFS=$'\t' read -r name pkg; do
      echo "- ${name} ${pkg}"
    done
    echo ""
    echo "Fix the skip (preferred), or add a line to ${BASELINE}${PLATFORM:+ (${HINT_BASELINE} if it skips only on ${GOOS})}:"
    printf '%s\n' "$NEW_SKIPS" | while IFS=$'\t' read -r name pkg; do
      echo "  ${name} ${pkg} # <why this skip is acceptable>"
    done
  } | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
  echo ""
  echo "TEST SKIP GATE FAILED: a test skipped without a baseline entry (crux#248)"
  exit 1
fi
echo "All skipped tests are accounted for by the baseline" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
