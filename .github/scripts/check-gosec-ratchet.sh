#!/usr/bin/env bash
# check-gosec-ratchet.sh — no-new-findings ratchet over a gosec report.
#
# Blocks new gosec findings while grandfathering the backlog that existed
# when the ratchet landed (crux#661): the scan step used to carry
# continue-on-error: true — justified by a hive tracker that closed without
# delivering the promised flip — so the lane could never fail and a new
# HIGH-severity finding was a log line no merge decision read. Now:
#
#   - a finding (rule, file, line) the baseline carries passes;
#   - a finding the baseline does not carry fails the gate;
#   - a baseline entry with no matching finding is a cleanup hint, not a
#     failure — shrinking the backlog (crux#662) is always allowed.
#
# The report is the golint-format file gosec writes for
#   gosec -no-fail -exclude-generated -fmt golint -out <report> ./...
# one "<file>:<line>:<col>: <details> (Rule:G###, Severity:…, Confidence:…)"
# line per finding. -no-fail because gosec exits 1 whenever it reports
# anything and the tree carries a baselined backlog — this script owns the
# verdict. gosec v2.29.0 has no -baseline flag, hence this wrapper.
#
# Baseline format: one "<rule> <path>:<line>" entry per line, path relative
# to the module root; blank lines and lines starting with # are ignored.
#
# Usage: .github/scripts/check-gosec-ratchet.sh <report> [baseline]
#   Run from the module root; the report's absolute paths are made
#   module-relative before the comparison. The baseline defaults to
#   .github/gosec-baseline.txt. Exit 0 = pass, 1 = ratchet violated or the
#   report is unusable, 2 = usage or malformed baseline.
set -euo pipefail

REPORT="${1:-}"
BASELINE="${2:-.github/gosec-baseline.txt}"

usage() {
  echo "usage: $0 <report> [baseline]" >&2
}

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ] || [ -z "$REPORT" ]; then
  usage
  exit 2
fi
if [ ! -f "$REPORT" ]; then
  echo "::error::gosec report $REPORT not found — did the scan step run?" >&2
  exit 1
fi
if [ ! -f "$BASELINE" ]; then
  echo "::error::baseline $BASELINE not found" >&2
  exit 2
fi

# Validate the baseline up front: a typo must not silently grandfather a
# finding (or un-grandfather one and fail for the wrong reason).
if ! awk '
  /^[[:space:]]*(#|$)/ { next }
  NF != 2 || $1 !~ /^G[0-9]+$/ || $2 !~ /^[^:]+:[0-9]+$/ {
    printf "%s:%d: malformed entry: %s\n", FILENAME, FNR, $0; bad = 1; next
  }
  seen[$1 " " $2]++ { printf "%s:%d: duplicate entry: %s\n", FILENAME, FNR, $0; bad = 1 }
  END { exit bad }
' "$BASELINE" >&2; then
  echo "::error::$BASELINE is malformed (expected \"<rule> <path>:<line>\" per line)" >&2
  exit 2
fi

# One "<rule> <path>:<line> <severity>" record per reported finding, the
# path made module-relative (gosec writes absolute paths). Lines that do
# not parse are ignored: a wholesale format change leaves the report with
# zero findings, which the zero-findings guard below fails closed on.
current="$(
  awk -v pwd="$PWD" '
    {
      if (!match($0, /\(Rule:G[0-9]+, Severity:[A-Z]+,/)) next
      meta = substr($0, RSTART, RLENGTH)
      sub(/^\(Rule:/, "", meta)
      sub(/, Severity:/, " ", meta)
      sub(/,$/, "", meta)
      split(meta, m, " ")
      rule = m[1]; sev = m[2]
      split($0, f, ":")
      # f[2] may carry a "start-end" range for multi-line findings; the
      # golint writer already reduces it to the start line, this keeps the
      # gate right should that ever change.
      if (f[2] !~ /^[0-9]+(-[0-9]+)?$/ || f[3] !~ /^[0-9]+$/) next
      split(f[2], ln, "-")
      path = f[1]
      if (index(path, pwd "/") == 1) path = substr(path, length(pwd) + 2)
      else if (path ~ /^\.\//) sub(/^\.\//, "", path)
      key = rule " " path ":" ln[1]
      if (key in seen) next
      seen[key] = 1
      print key, sev
    }
  ' "$REPORT" | LC_ALL=C sort
)"

# First input is the baseline, second the current findings. Match on
# FILENAME, not FNR == NR: with a zero-byte baseline NR never advances
# during it, and the first current record would be read as a baseline
# entry and grandfathered. Errors and notices are GitHub annotations, so
# they also show on the PR diff.
status=0
awk -v baseline="$BASELINE" '
  FILENAME == baseline {
    if ($0 ~ /^[[:space:]]*(#|$)/) next
    base[$1 " " $2] = 1
    basecount++
    next
  }
  NF == 0 { next }
  {
    key = $1 " " $2
    present[key] = 1
    found++
    if (!(key in base)) {
      split($2, loc, ":")
      printf "::error file=%s,line=%s::gosec %s at %s:%s (severity %s) is new, not in the baseline. Fix it, or move the baseline entry if your edit only shifted an existing finding to this line: %s %s\n", loc[1], loc[2], $1, loc[1], loc[2], $3, $1, $2
      new++
      fail = 1
    }
  }
  END {
    if (found == 0 && basecount > 0) {
      printf "::error::the report carries no findings while the baseline has %d entries. Either gosec scanned nothing (check the scan step log) or every finding was fixed — empty the baseline.\n", basecount
      fail = 1
    }
    for (key in base)
      if (!(key in present)) {
        printf "::notice::%s no longer reported. Remove this line from %s: %s\n", key, baseline, key
        stale++
      }
    printf "gosec ratchet: %d finding(s), %d new, %d stale baseline entries\n", found, new, stale
    exit fail
  }
' "$BASELINE" - <<<"$current" || status=$?

if [ "$status" -ne 0 ]; then
  echo "GOSEC RATCHET GATE FAILED — see the annotations above." >&2
fi
exit "$status"
