#!/usr/bin/env bash
# Exercises check-gosec-ratchet.sh with synthetic gosec golint-format
# reports: no Go toolchain or gosec run is used. Each case builds a report
# (and, where the case needs it, a baseline) in a scratch module directory,
# runs the gate, then asserts the exit status and the verdict it prints.
#
# The gate's job is to fail closed. In CI it normally sees a report whose
# findings all sit in the baseline, so every failure branch (a finding the
# baseline does not carry, a missing report, a report with no findings
# under a non-empty baseline, a malformed baseline, a duplicate entry)
# would otherwise run for the first time on the day it matters. This test
# runs them on every change to the script.
#
# Usage: bash .github/scripts/test-check-gosec-ratchet.sh   (any directory)
set -uo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-gosec-ratchet.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/gosec-ratchet-test.XXXXXX")"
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

# The gate reads the baseline from .github/gosec-baseline.txt relative to
# its working directory and strips its own $PWD from the report's absolute
# paths, so each case runs from a scratch module it can rewrite at will.
MODULE="$TMP/module"
mkdir -p "$MODULE/.github"

# scratch_baseline CONTENT-...: (re)write the scratch module's baseline.
scratch_baseline() {
  : >"$MODULE/.github/gosec-baseline.txt"
  printf '%s\n' "$@" >>"$MODULE/.github/gosec-baseline.txt"
}

# report NAME, then golint-format lines on stdin: write the scratch
# module's report.
report() {
  cat >"$MODULE/$1"
}

# finding RELPATH LINE RULE SEVERITY -> one golint-format finding line, the
# path absolute under the scratch module exactly as gosec writes it.
finding() {
  printf '%s/%s:%s:12: [CWE-000] synthetic finding (Rule:%s, Severity:%s, Confidence:LOW)\n' \
    "$MODULE" "$1" "$2" "$3" "$4"
}

out="" rc=0
run_gate() { # run_gate REPORT-NAME [extra gate args...]
  local name="$1"; shift
  out="$(cd "$MODULE" && bash "$SCRIPT" "$name" "$@" 2>&1)" && rc=0 || rc=$?
}

echo "case: a report whose findings all sit in the baseline"
scratch_baseline \
  "G101 agent/manager_tokens.go:111" \
  "G115 internal/streamtail/streamtail.go:33"
report report.txt <<EOF
$(finding agent/manager_tokens.go 111 G101 HIGH)
$(finding internal/streamtail/streamtail.go 33 G115 HIGH)
EOF
run_gate report.txt
assert_exit 0 "$rc" "a fully baselined report passes"
assert_contains "$out" "gosec ratchet: 2 finding(s), 0 new, 0 stale baseline entries" "prints the pass verdict with counts"
assert_not_contains "$out" "::error" "no failure annotation"
assert_not_contains "$out" "::notice" "no cleanup hint when nothing changed"

echo "case: a finding the baseline does not carry"
scratch_baseline "G101 agent/manager_tokens.go:111"
report report.txt <<EOF
$(finding agent/manager_tokens.go 111 G101 HIGH)
$(finding proxy/inference_resilience.go 245 G404 HIGH)
EOF
run_gate report.txt
assert_exit 1 "$rc" "an unbaselined finding fails"
assert_contains "$out" "::error file=proxy/inference_resilience.go,line=245::gosec G404 at proxy/inference_resilience.go:245 (severity HIGH) is new" "annotates the new finding with its severity"
assert_contains "$out" "G404 proxy/inference_resilience.go:245" "prints the exact baseline line to move or fix"
assert_contains "$out" "GOSEC RATCHET GATE FAILED" "prints the failure banner"

echo "case: a fixed finding is a cleanup hint, not a failure"
scratch_baseline \
  "G101 agent/manager_tokens.go:111" \
  "G204 sandbox/exec.go:40"
report report.txt <<EOF
$(finding agent/manager_tokens.go 111 G101 HIGH)
EOF
run_gate report.txt
assert_exit 0 "$rc" "a baselined finding going away passes"
assert_contains "$out" "G204 sandbox/exec.go:40 no longer reported" "names the fixed finding"
assert_contains "$out" "Remove this line from .github/gosec-baseline.txt: G204 sandbox/exec.go:40" "prints the line to remove"
assert_contains "$out" "1 stale baseline entries" "counts the stale entry"

echo "case: a new finding fails even alongside a stale entry"
scratch_baseline "G204 sandbox/exec.go:40"
report report.txt <<EOF
$(finding proxy/inference_resilience.go 245 G404 HIGH)
EOF
run_gate report.txt
assert_exit 1 "$rc" "the new finding still fails"
assert_contains "$out" "G404 at proxy/inference_resilience.go:245" "the new finding is reported"
assert_contains "$out" "G204 sandbox/exec.go:40 no longer reported" "the stale hint is reported too"

echo "case: an edit that shifts a baselined finding to a new line"
scratch_baseline "G101 agent/manager_tokens.go:111"
report report.txt <<EOF
$(finding agent/manager_tokens.go 113 G101 HIGH)
EOF
run_gate report.txt
assert_exit 1 "$rc" "the moved line reads as a new finding"
assert_contains "$out" "agent/manager_tokens.go:113" "names the new line"
assert_contains "$out" "G101 agent/manager_tokens.go:111 no longer reported" "hints the stale entry to move"

echo "case: relative ./ paths in the report are normalised"
scratch_baseline "G101 agent/manager_tokens.go:111"
report report.txt <<EOF
./agent/manager_tokens.go:111:12: [CWE-000] synthetic finding (Rule:G101, Severity:HIGH, Confidence:LOW)
EOF
run_gate report.txt
assert_exit 0 "$rc" "a ./-prefixed path matches the module-relative baseline"

echo "case: the same finding twice in the report is counted once"
scratch_baseline "G101 agent/manager_tokens.go:111"
report report.txt <<EOF
$(finding agent/manager_tokens.go 111 G101 HIGH)
$(finding agent/manager_tokens.go 111 G101 HIGH)
EOF
run_gate report.txt
assert_exit 0 "$rc" "a duplicated report line passes against one entry"
assert_contains "$out" "1 finding(s)" "counted once"

echo "case: report lines that are not findings are ignored"
scratch_baseline "G101 agent/manager_tokens.go:111"
report report.txt <<EOF
[gosec] 2026/12/31 05:08:22 Checking file: /somewhere/agent/manager_tokens.go
$(finding agent/manager_tokens.go 111 G101 HIGH)
EOF
run_gate report.txt
assert_exit 0 "$rc" "gosec's own log lines do not disturb the gate"

echo "case: a multi-line finding keys on its start line"
scratch_baseline "G115 internal/streamtail/streamtail.go:33"
report report.txt <<EOF
$MODULE/internal/streamtail/streamtail.go:33-36:12: [CWE-190] synthetic finding (Rule:G115, Severity:HIGH, Confidence:MEDIUM)
EOF
run_gate report.txt
assert_exit 0 "$rc" "the range reduces to its start line"

echo "case: a report with no findings under a non-empty baseline fails closed"
scratch_baseline "G101 agent/manager_tokens.go:111"
: >"$MODULE/report.txt"
run_gate report.txt
assert_exit 1 "$rc" "an empty report with a non-empty baseline fails"
assert_contains "$out" "the report carries no findings while the baseline has 1 entries" "names the suspicion"
assert_contains "$out" "check the scan step log" "points at the scan step"

echo "case: an empty report with an empty baseline is the end state"
scratch_baseline
: >"$MODULE/report.txt"
run_gate report.txt
assert_exit 0 "$rc" "zero findings and an empty baseline pass"
assert_contains "$out" "gosec ratchet: 0 finding(s), 0 new, 0 stale baseline entries" "prints the zero verdict"

echo "case: a missing report fails"
scratch_baseline "G101 agent/manager_tokens.go:111"
run_gate does-not-exist.txt
assert_exit 1 "$rc" "a missing report is a workflow error"
assert_contains "$out" "gosec report does-not-exist.txt not found" "names the report"

echo "case: baseline validation"
scratch_baseline "G101 agent/manager_tokens.go:111" "G101 agent/manager_tokens.go:111"
report report.txt <<EOF
$(finding agent/manager_tokens.go 111 G101 HIGH)
EOF
run_gate report.txt
assert_exit 2 "$rc" "a duplicate entry is malformed"
assert_contains "$out" "duplicate entry" "names the duplicate"
scratch_baseline "G101 agent/manager_tokens.go"
run_gate report.txt
assert_exit 2 "$rc" "an entry without a line number is malformed"
assert_contains "$out" "malformed entry" "names the malformed line"
scratch_baseline "no rule here"
run_gate report.txt
assert_exit 2 "$rc" "an entry without a rule is malformed"
run_gate report.txt does-not-exist.txt
assert_exit 2 "$rc" "a missing baseline is a usage error"
assert_contains "$out" "baseline does-not-exist.txt not found" "names the baseline"

echo "case: argument validation"
out="$(cd "$MODULE" && bash "$SCRIPT" 2>&1)" && rc=0 || rc=$?
assert_exit 2 "$rc" "no arguments is a usage error"
assert_contains "$out" "usage:" "prints usage"
out="$(cd "$MODULE" && bash "$SCRIPT" report.txt .github/gosec-baseline.txt extra 2>&1)" && rc=0 || rc=$?
assert_exit 2 "$rc" "three arguments is a usage error"

echo "case: an explicit baseline argument is honoured"
scratch_baseline "G101 agent/manager_tokens.go:111"
printf '# explicit baseline\nG101 agent/manager_tokens.go:111\nG204 sandbox/exec.go:40\n' \
  >"$MODULE/other-baseline.txt"
report report.txt <<EOF
$(finding agent/manager_tokens.go 111 G101 HIGH)
EOF
run_gate report.txt other-baseline.txt
assert_exit 0 "$rc" "the explicit baseline is used"
assert_contains "$out" "gosec ratchet: 1 finding(s), 0 new, 1 stale baseline entries" "scores against the explicit baseline"
assert_contains "$out" "Remove this line from other-baseline.txt: G204 sandbox/exec.go:40" "hints name the explicit baseline"

echo
if [ "$failures" -eq 0 ]; then
  echo "check-gosec-ratchet tests: all passed"
  exit 0
fi
echo "check-gosec-ratchet tests: $failures failure(s)"
exit 1
