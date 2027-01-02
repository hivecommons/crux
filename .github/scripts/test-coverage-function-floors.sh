#!/usr/bin/env bash
# Exercises coverage-function-floors.sh over a hermetic fixture module: the
# fixture's coverage profiles are hand-written (so the figures are exact and
# known), and `go tool cover -func` runs for real against the fixture's
# source — the gate's parsing is checked against the tool's actual output
# format, not a guess at it. No repo code is built or tested.
#
# The gate's job is to fail closed. In CI it only ever sees a green union,
# so every failure branch (below floor, exactly at floor, one tenth under,
# baselined, stale, unmatched, zero-statement, union merge, mode mismatch,
# statement-count mismatch, no blocks, no functions, malformed baseline
# lines, vacuous inputs, the per-package floor override, the next-floor
# report) would otherwise run for the first time on the day it matters.
# This test runs them on every change to the script.
#
# Usage: bash .github/scripts/test-coverage-function-floors.sh   (any cwd; go required)
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${ROOT}/.github/scripts/coverage-function-floors.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/coverage-function-floors-test.XXXXXX")"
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
assert_fail() {
  local got="$1" msg="$2"
  if [ "$got" -ne 0 ]; then pass "$msg (exit $got)"; else bad "$msg (expected a nonzero exit, got 0)"; fi
}

# The fixture module. a.go's functions line up with the hand-written
# profiles below:
#   Empty        line 3   no blocks            -> 0.0% printed, no statements
#   Guard        line 5   2/2 covered          -> 100.0%
#   AtFloor      line 12  3/4 covered          -> 75.0%, exactly at the floor
#   OnlyViaUnion line 22  1/2 in rest, 2/2 union-> 100.0% only through the merge
#   Uncovered    line 29  0/2                  -> 0.0%
#   JustBelow    line 36  749/1000             -> 74.9%, one tenth under
FIX="$TMP/fixture"
mkdir -p "$FIX/sub" "$FIX/.github"
cat >"$FIX/go.mod" <<'EOF'
module example.com/fixture

go 1.21
EOF
cat >"$FIX/a.go" <<'EOF'
package fixture

func Empty() {}

func Guard(x int) int {
	if x > 0 {
		return x
	}
	return -x
}

func AtFloor(x int) int {
	if x > 0 {
		return x
	}
	if x < 0 {
		return -x
	}
	return 0
}

func OnlyViaUnion(x int) int {
	if x > 0 {
		return x
	}
	return -x
}

func Uncovered(x int) int {
	if x > 0 {
		return x * 2
	}
	return -x * 2
}

func JustBelow(x int) int {
	if x > 0 {
		return x * 3
	}
	return -x * 3
}
EOF
cat >"$FIX/sub/b.go" <<'EOF'
package sub

func Half(x int) int {
	return x / 2
}
EOF
# c.go has no function declarations at all: a profile that references only
# it scores zero functions, and its package-level function literal's block
# belongs to no function.
cat >"$FIX/c.go" <<'EOF'
package fixture

var lit = func() int { return 1 }
EOF

# The rest lane's profile: every package's own blocks.
cat >"$FIX/rest.profile" <<'EOF'
mode: atomic
example.com/fixture/a.go:6.2,7.10 1 4
example.com/fixture/a.go:9.2,9.10 1 4
example.com/fixture/a.go:12.20,12.60 1 0
example.com/fixture/a.go:13.2,14.10 1 1
example.com/fixture/a.go:16.2,17.11 1 1
example.com/fixture/a.go:19.2,19.10 1 1
example.com/fixture/a.go:23.2,24.10 1 5
example.com/fixture/a.go:26.2,26.10 1 0
example.com/fixture/a.go:30.2,31.12 1 0
example.com/fixture/a.go:33.2,33.12 1 0
example.com/fixture/a.go:37.2,38.12 749 1
example.com/fixture/a.go:40.2,40.12 251 0
EOF
# The agent lane's profile: re-runs a package the rest lane also scores
# (OnlyViaUnion's second block, count 3 where rest saw 0 — the union's max)
# and one file only this lane touches.
cat >"$FIX/agent.profile" <<'EOF'
mode: atomic
example.com/fixture/a.go:26.2,26.10 1 3
example.com/fixture/sub/b.go:3.2,3.12 1 2
EOF

# run_gate CASE [SCRIPT] -- ARGS...
# Runs the gate (default: the real one) from the fixture module root with
# the summary env unset, leaving stdout+stderr in $TMP/<case>.out and the
# exit status in RC.
run_gate() {
  local name="$1"; shift
  local script="$SCRIPT"
  if [ "$1" != "--" ]; then script="$1"; shift; fi
  shift
  (
    cd "$FIX" && env -u GITHUB_STEP_SUMMARY GOWORK=off bash "$script" "$@"
  ) >"$TMP/$name.out" 2>&1
  RC=$?
  OUT="$(cat "$TMP/$name.out")"
}

# write_baseline [entries...] -- one baseline line per argument, or empty
# for a baseline with no entries.
write_baseline() {
  : >"$FIX/.github/function-coverage-baseline.txt"
  local line
  for line in "$@"; do
    printf '%s\n' "$line" >>"$FIX/.github/function-coverage-baseline.txt"
  done
}

echo "case: every function at, above or baselined against its floor"
write_baseline \
  'example.com/fixture/a.go:Guard 100.0% # stale entry: above its floor' \
  'example.com/fixture/a.go:JustBelow 74.9% # fixture residue: the one-tenth-under case' \
  'example.com/fixture/a.go:Uncovered 0.0% # fixture residue: the zero case' \
  'example.com/fixture/a.go:Gone 50.0% # matches no scored function'
run_gate green -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 0 "$RC" "green union passes"
assert_contains "$OUT" "All scored functions meet their coverage floor" "prints the pass verdict"
assert_contains "$OUT" "7 functions scored: 4 at or above their floor, 2 baselined, 1 with no statements" "counts passes, baselined entries and statement-less functions"
assert_contains "$OUT" "example.com/fixture/a.go:Uncovered: 0.0% (floor 75%, baselined at 0.0%)" "baselined entry reported with both figures"
assert_contains "$OUT" "example.com/fixture/a.go:JustBelow: 74.9% (floor 75%, baselined at 74.9%)" "one-tenth-under function reported as baselined"
assert_not_contains "$OUT" "FUNCTION COVERAGE GATE FAILED" "no failure banner on a green union"
assert_not_contains "$OUT" "example.com/fixture/a.go:AtFloor: 75.0% (floor 75%)" "a function exactly at its floor neither fails nor needs an entry"
assert_not_contains "$OUT" "example.com/fixture/a.go:AtFloor 75.0% #" "a function exactly at its floor gets no paste-ready entry"
assert_contains "$OUT" "### Below the next floor (80%, not enforced)" "reports the functions the next floor would catch"
assert_contains "$OUT" "1 function meets its floor but scores below 80%" "counts the functions below the next floor"
assert_contains "$OUT" "example.com/fixture/a.go:AtFloor: 75.0% (floor 75%, next 80%)" "a function between the floor and the next floor is listed"
assert_not_contains "$OUT" "example.com/fixture/a.go:JustBelow: 74.9% (floor 75%, next" "a baselined function is not listed again below the next floor"
assert_not_contains "$OUT" "example.com/fixture/sub/b.go:Half: 100.0% (floor 75%, next" "a function above the next floor is not listed"
assert_not_contains "$OUT" "example.com/fixture/a.go:Empty" "a statement-less function is skipped, not scored at its printed 0.0%"
assert_contains "$OUT" "example.com/fixture/a.go:Guard: 100.0% (floor 75%) — meets its floor, baseline entry no longer needed" "an entry whose function climbed is a cleanup hint"
assert_contains "$OUT" "example.com/fixture/a.go:Gone (baselined at 50.0%): no scored function matches" "an entry matching nothing is a cleanup hint"
leftover=""
for entry in "$FIX"/* "$FIX"/.[!.]*; do
  [ -e "$entry" ] || continue
  case "${entry##*/}" in
    a.go | c.go | go.mod | rest.profile | agent.profile | sub | .github) ;;
    *) leftover="${leftover} ${entry}" ;;
  esac
done
if [ -z "$leftover" ]; then
  pass "scratch files removed on exit"
else
  bad "scratch files left behind:${leftover}"
fi

echo "case: the union counts a block either lane reached"
# Drop the agent profile and OnlyViaUnion falls to 50%, below the floor —
# the green case above passes only because the merge took the max count.
run_gate union-rest-only -- "$FIX/rest.profile"
assert_fail "$RC" "the rest profile alone leaves OnlyViaUnion below the floor"
assert_contains "$OUT" "example.com/fixture/a.go:OnlyViaUnion: 50.0% (floor 75%)" "names the function the union was carrying"

echo "case: baselined scores are enforced to one decimal place"
write_baseline \
  'example.com/fixture/a.go:JustBelow 75.0% # fixture regression by one tenth' \
  'example.com/fixture/a.go:Uncovered 0.0% # unchanged below-floor function'
run_gate regression -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "a score below the baseline fails"
assert_contains "$OUT" "example.com/fixture/a.go:JustBelow: 74.9% (baselined at 75.0%)" "names the regression and its baseline"
assert_not_contains "$OUT" "# TODO:" "a regression does not propose lowering the baseline"

echo "case: gains pass and reaching the floor makes an entry removable"
write_baseline \
  'example.com/fixture/a.go:AtFloor 74.0% # safely removable at the floor' \
  'example.com/fixture/a.go:JustBelow 74.8% # improved, still below the floor' \
  'example.com/fixture/a.go:Uncovered 0.0% # unchanged below-floor function'
run_gate gains -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 0 "$RC" "an improved below-floor score passes"
assert_contains "$OUT" "example.com/fixture/a.go:AtFloor: 75.0% (floor 75%) — meets its floor" "reaching the floor emits a cleanup hint"

echo "case: below-floor functions without baseline entries fail"
write_baseline \
  'example.com/fixture/a.go:Guard 100.0% # stale entry' \
  'example.com/fixture/a.go:Gone 50.0% # matches nothing'
run_gate below -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "unbaselined below-floor functions fail"
assert_contains "$OUT" "FUNCTION COVERAGE GATE FAILED" "prints the failure banner"
assert_contains "$OUT" "example.com/fixture/a.go:Uncovered: 0.0% (floor 75%)" "names the function, figure and floor"
assert_contains "$OUT" "example.com/fixture/a.go:JustBelow: 74.9% (floor 75%)" "74.9 does not meet a floor of 75"
assert_contains "$OUT" "example.com/fixture/a.go:Uncovered 0.0% # TODO: why this residue is acceptable; tracking issue" "prints a paste-ready baseline entry"

echo "case: the per-package floor override applies"
# A scratch copy of the gate with [fixture]=90 folded into
# PKG_FUNC_THRESHOLD, the way UNTESTED_CMD_MAINS is exercised in
# test-coverage-floors.sh: AtFloor (75.0%) now sits below its floor while
# the baselined entries keep passing.
OVERRIDE_SCRIPT="$TMP/coverage-function-floors-override.sh"
sed "s|^  # (no per-package function-floor overrides yet)$|  [fixture]=90|" "$SCRIPT" >"$OVERRIDE_SCRIPT"
if grep -qx "  \[fixture\]=90" "$OVERRIDE_SCRIPT"; then pass "scratch copy carries the fixture override"; else bad "could not patch PKG_FUNC_THRESHOLD in the scratch copy"; fi
write_baseline \
  'example.com/fixture/a.go:JustBelow 74.9% # fixture residue' \
  'example.com/fixture/a.go:Uncovered 0.0% # fixture residue'
run_gate override "$OVERRIDE_SCRIPT" -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "AtFloor fails against the raised floor"
assert_contains "$OUT" "example.com/fixture/a.go:AtFloor: 75.0% (floor 90%)" "names the override floor"
assert_contains "$OUT" "example.com/fixture/a.go:JustBelow: 74.9% (floor 90%, baselined at 74.9%)" "a baselined entry passes under the raised floor too"
assert_not_contains "$OUT" ", next 80%)" "a package whose floor is already above the next floor is not listed"

echo "case: the next-floor report is worst first and never fails"
# A scratch copy with the next floor above every figure: each passing,
# unbaselined function is listed, lowest figure first, then by key.
NEXT_SCRIPT="$TMP/coverage-function-floors-next.sh"
sed "s|^NEXT_THRESHOLD=80$|NEXT_THRESHOLD=101|" "$SCRIPT" >"$NEXT_SCRIPT"
if grep -qx "NEXT_THRESHOLD=101" "$NEXT_SCRIPT"; then pass "scratch copy carries the raised next floor"; else bad "could not patch NEXT_THRESHOLD in the scratch copy"; fi
write_baseline \
  'example.com/fixture/a.go:JustBelow 74.9% # fixture residue' \
  'example.com/fixture/a.go:Uncovered 0.0% # fixture residue'
run_gate next-order "$NEXT_SCRIPT" -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 0 "$RC" "functions below the next floor do not fail the gate"
assert_contains "$OUT" "4 functions meet their floor but score below 101%" "counts every passing unbaselined function"
keys="$(grep -F ', next 101%)' <<<"$OUT" | sed 's/^[^:]*:\([A-Za-z]*\):.*/\1/' | tr '\n' ' ')"
if [ "$keys" = "AtFloor Guard OnlyViaUnion Half " ]; then pass "listed worst first, then by key"; else bad "next-floor order: got '$keys'"; fi
NONE_SCRIPT="$TMP/coverage-function-floors-none.sh"
sed "s|^NEXT_THRESHOLD=80$|NEXT_THRESHOLD=75|" "$SCRIPT" >"$NONE_SCRIPT"
run_gate next-none "$NONE_SCRIPT" -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 0 "$RC" "an empty next-floor list passes"
assert_contains "$OUT" "No unbaselined function scores below the next floor (75%)" "says when the default floor can be raised"
assert_not_contains "$OUT" "### Below the next floor" "no next-floor section when nothing is below it"

echo "case: mismatched profiles fail closed"
sed 's/^mode: atomic$/mode: count/' "$FIX/agent.profile" >"$TMP/agent-countmode.profile"
run_gate modemix -- "$FIX/rest.profile" "$TMP/agent-countmode.profile"
assert_fail "$RC" "a profile in a different mode fails"
assert_contains "$OUT" "mode mismatch" "names the mode mismatch"
sed 's/^example.com\/fixture\/a.go:26.2,26.10 1 3$/example.com\/fixture\/a.go:26.2,26.10 2 3/' "$FIX/agent.profile" >"$TMP/agent-numstmt.profile"
run_gate numstmt -- "$FIX/rest.profile" "$TMP/agent-numstmt.profile"
assert_fail "$RC" "the same block with two statement counts fails"
assert_contains "$OUT" "inconsistent statement count" "names the inconsistent count"
printf 'mode: atomic\nnot a profile line\n' >"$TMP/garbage.profile"
run_gate garbage -- "$TMP/garbage.profile"
assert_fail "$RC" "an unparseable profile line fails"
assert_contains "$OUT" "unparseable profile line" "names the bad line"
printf 'mode: atomic\n' >"$TMP/modeonly.profile"
run_gate modeonly -- "$TMP/modeonly.profile"
assert_fail "$RC" "a profile with no blocks fails"
assert_contains "$OUT" "no coverage blocks parsed" "names the missing blocks"
run_gate partial -- "$FIX/rest.profile" "$TMP/modeonly.profile"
assert_fail "$RC" "a lane profile that contributed no blocks fails on its own"
assert_contains "$OUT" "contributed no blocks" "names the profile that contributed nothing"

echo "case: a profile whose files contain no functions fails closed"
cat >"$TMP/vacuous.profile" <<'EOF'
mode: atomic
example.com/fixture/c.go:3.17,3.35 1 1
EOF
run_gate vacuous -- "$TMP/vacuous.profile"
assert_fail "$RC" "scoring zero functions fails rather than passing vacuously"
assert_contains "$OUT" "no functions scored from the union profile" "names the cause"

echo "case: argument and input validation"
run_gate noargs --
assert_exit 2 "$RC" "no arguments is a usage error"
assert_contains "$OUT" "usage:" "prints usage"
: >"$TMP/empty.profile"
run_gate empty -- "$TMP/empty.profile"
assert_exit 1 "$RC" "an empty profile fails"
assert_contains "$OUT" "::error::" "empty profile is reported as a workflow error"
run_gate absent -- "$TMP/does-not-exist.profile"
assert_exit 1 "$RC" "a missing profile fails"

echo "case: a malformed baseline fails closed"
write_baseline 'example.com/fixture/a.go:Uncovered 0.0 no reason'
run_gate badfig -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "a figure without the percent sign fails"
assert_contains "$OUT" "figure must be NN.N%" "names the malformed figure"
write_baseline 'example.com/fixture/a.go:Uncovered 0.0% reason without the hash'
run_gate badreason -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "an entry without a # reason fails"
assert_contains "$OUT" "entry must end with" "names the missing reason"
write_baseline 'example.com/fixture/a.go 0.0% # key without a function name'
run_gate badkey -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "a key without a function name fails"
assert_contains "$OUT" "key must be" "names the malformed key"
write_baseline \
  'example.com/fixture/a.go:Uncovered 0.0% # first' \
  'example.com/fixture/a.go:Uncovered 0.0% # duplicate'
run_gate dupkey -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "a duplicate entry fails"
assert_contains "$OUT" "duplicate entry" "names the duplicate"
write_baseline
run_gate nobaseline -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "an empty baseline fails on the below-floor functions, not vacuously"
assert_contains "$OUT" "FUNCTION COVERAGE GATE FAILED" "still prints the failure banner"

echo "case: the baseline is read relative to the module root"
rm -f "$FIX/.github/function-coverage-baseline.txt"
run_gate nobaselinefile -- "$FIX/rest.profile" "$FIX/agent.profile"
assert_exit 1 "$RC" "a missing baseline file fails"
assert_contains "$OUT" "function-coverage-baseline.txt not found" "says to run from the module root"
write_baseline 'example.com/fixture/a.go:Uncovered 0.0% # restored'

echo "case: GITHUB_STEP_SUMMARY receives the report"
SUMMARY="$TMP/summary.md"
: >"$SUMMARY"
(
  cd "$FIX" && env GITHUB_STEP_SUMMARY="$SUMMARY" GOWORK=off bash "$SCRIPT" "$FIX/rest.profile" "$FIX/agent.profile"
) >/dev/null 2>&1 || true
assert_contains "$(cat "$SUMMARY")" "## Per-function coverage (Linux union)" "report heading written to the step summary"
assert_contains "$(cat "$SUMMARY")" "Baselined residue" "baselined section written to the step summary"

echo
if [ "$failures" -eq 0 ]; then
  echo "coverage-function-floors tests: all passed"
  exit 0
fi
echo "coverage-function-floors tests: $failures failure(s)"
exit 1
