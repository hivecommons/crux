#!/usr/bin/env bash
# Exercises v6-drift-report.sh against synthetic crux and hive v6
# repositories: each case builds throwaway git repos with commits at
# controlled committer dates, runs the report, and asserts the exit status
# and the rows it prints.
#
# On the real trees the report only ever succeeds, so every failure branch
# (a v6-ahead / crux-ahead / v6-only row, the path and module rewrites,
# crux-only files staying off the rows, the silent-revert alarm, the
# v6-caught-up and port-adopted resolutions, a v6 change that lands only
# through a merge commit, a missing or unparsable previous report, usage
# errors) would otherwise run for the first time on the day it matters.
#
# Usage: bash .github/scripts/test-v6-drift-report.sh
#   (from anywhere; the script under test takes repo paths, so the cases
#   build their own throwaway repositories)
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${ROOT}/.github/scripts/v6-drift-report.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/v6-drift-report-test.XXXXXX")"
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
run() { # run <args...>
  out="$(bash "$SCRIPT" "$@" 2>&1)" && rc=0 || rc=$?
}

mkrepo() { # mkrepo <dir>
  git init -q "$1"
  git -C "$1" config user.email tester@example.com
  git -C "$1" config user.name "Drift Selftest"
  git -C "$1" config commit.gpgsign false
}

commit() { # commit <repo> <iso-date> <message> — commit the working tree
  local repo="$1" when="$2" msg="$3"
  git -C "$repo" add -A
  GIT_AUTHOR_DATE="$when" GIT_COMMITTER_DATE="$when" git -C "$repo" commit -q -m "$msg"
}

# --- scenario A: the row directions and the rewrites -----------------------

HIVE="$TMP/hive"
CRUX="$TMP/crux"
mkrepo "$HIVE"
mkrepo "$CRUX"

mkdir -p "$HIVE/src/crux"
printf 'shared\n' >"$HIVE/src/crux/common.go"
printf 'module readme\n' >"$HIVE/src/crux/README.md"
printf 'import "github.com/hivecommons/hive/crux/agent"\n' >"$HIVE/src/crux/oldmod.go"
# The substrateapi shape: both sides embed the OLD module path and are
# otherwise byte-identical, so a one-sided rewrite would row them forever.
printf 'option go_package = "github.com/hivecommons/hive/crux/sandbox/substrateapi";\n' >"$HIVE/src/crux/samemod.proto"
printf 'v6 content\n' >"$HIVE/src/crux/v6only.go"
printf 'v6 side\n' >"$HIVE/src/crux/both.go"
printf 'ahead old\n' >"$HIVE/src/crux/ahead.go"
commit "$HIVE" '2026-12-01T10:00:00' 'v6 base'

printf 'shared\n' >"$CRUX/common.go"
mkdir -p "$CRUX/docs" # the README.md rewrite maps v6's file into docs/
printf 'module readme\n' >"$CRUX/docs/MODULE.md"
printf 'import "github.com/hivecommons/crux/agent"\n' >"$CRUX/oldmod.go"
printf 'option go_package = "github.com/hivecommons/hive/crux/sandbox/substrateapi";\n' >"$CRUX/samemod.proto"
printf 'new here\n' >"$CRUX/cruxnew.go"
printf 'crux decided\n' >"$CRUX/both.go"
printf 'ahead old\n' >"$CRUX/ahead.go"
commit "$CRUX" '2026-12-02T10:00:00' 'crux base'

printf 'ahead new\n' >"$HIVE/src/crux/ahead.go"
commit "$HIVE" '2026-12-03T10:00:00' 'v6 moves ahead'

echo "case: rows carry their direction; rewrites converge; crux-only is not rowed"
run "$CRUX" "$HIVE" HEAD
assert_exit 0 "$rc" "divergence alone is not an error"
assert_contains "$out" '| `ahead.go` | v6-ahead |' "v6-ahead row"
assert_contains "$out" '| `both.go` | crux-ahead |' "crux-ahead row"
assert_contains "$out" '| `v6only.go` | v6-only |' "v6-only row"
assert_not_contains "$out" '`common.go`' "converged path stays off the rows"
assert_not_contains "$out" '`oldmod.go`' "module-path rewrite converges"
assert_not_contains "$out" '`samemod.proto`' "a byte-identical file embedding the old module path on both sides converges (the substrateapi shape)"
assert_contains "$out" '4 converged,' "the both-sides-old-module file is counted as converged"
assert_not_contains "$out" '`docs/MODULE.md`' "README.md maps to docs/MODULE.md and converges"
assert_not_contains "$out" '`cruxnew.go`' "crux-only path stays off the rows"
assert_contains "$out" '1 crux-only (counted, not rowed' "crux-only paths are counted"
printf '%s\n' "$out" >"$TMP/report-a1.md"

echo "case: a crux-ahead row that converges while v6 stands still is the alarm"
printf 'v6 side\n' >"$CRUX/both.go" # the silent revert of the crux decision
printf 'ahead new\n' >"$CRUX/ahead.go" # the proper port of the v6-ahead row
printf 'v6 content\n' >"$CRUX/v6only.go" # the port of the v6-only row
commit "$CRUX" '2026-12-04T10:00:00' 'a port that takes v6 side everywhere'
run --since "$TMP/report-a1.md" "$CRUX" "$HIVE" HEAD
assert_exit 1 "$rc" "the silent revert fails the run"
assert_contains "$out" '## Possible silent reverts' "has the alarm section"
assert_contains "$out" '`both.go` was crux-ahead and now matches v6 exactly' "names the reverted path"
assert_contains "$out" 'a port adopted v6 side' "the v6-ahead and v6-only rows read as adopted, not alarmed"
assert_not_contains "$out" '`ahead.go` was crux-ahead' "the ported v6-ahead row is not an alarm"

# --- scenario B: v6 catching up resolves a crux-ahead row -------------------

HIVE2="$TMP/hive2"
CRUX2="$TMP/crux2"
mkrepo "$HIVE2"
mkrepo "$CRUX2"

mkdir -p "$HIVE2/src/crux"
printf 'one\n' >"$HIVE2/src/crux/x.go"
commit "$HIVE2" '2026-12-01T10:00:00' 'v6 base'
printf 'two\n' >"$CRUX2/x.go"
commit "$CRUX2" '2026-12-02T10:00:00' 'crux decides'

echo "case: a crux-ahead row that converges because v6 moved reads as resolved"
run "$CRUX2" "$HIVE2" HEAD
assert_exit 0 "$rc" "crux-ahead divergence alone is not an error"
printf '%s\n' "$out" >"$TMP/report-b1.md"
printf 'two\n' >"$HIVE2/src/crux/x.go"
commit "$HIVE2" '2026-12-05T10:00:00' 'v6 back-ports the crux side'
run --since "$TMP/report-b1.md" "$CRUX2" "$HIVE2" HEAD
assert_exit 0 "$rc" "v6 catching up is not an alarm"
assert_contains "$out" 'left the rows: v6 moved' "names the resolved path"
assert_not_contains "$out" '## Possible silent reverts' "no alarm section"

# --- scenario C: a v6 change that lands only through a merge commit ---------

HIVE3="$TMP/hive3"
CRUX3="$TMP/crux3"
mkrepo "$HIVE3"
mkrepo "$CRUX3"

mkdir -p "$HIVE3/src/crux"
printf 'base\n' >"$HIVE3/src/crux/other.go"
commit "$HIVE3" '2026-12-01T10:00:00' 'v6 base'

# A side branch v6 later merges; it adds its own file.
v6_branch="$(git -C "$HIVE3" symbolic-ref --short HEAD)"
git -C "$HIVE3" checkout -q -b side
printf 'side\n' >"$HIVE3/src/crux/side.go"
commit "$HIVE3" '2026-12-02T10:00:00' 'v6 side branch'
git -C "$HIVE3" checkout -q "$v6_branch"

printf 'crux decided\n' >"$CRUX3/m.go"
commit "$CRUX3" '2026-12-03T10:00:00' 'crux decides'

# The merge's hand resolution creates src/crux/m.go inside the merge
# commit, absent from both parents (the v5 -> v6 forward-merge shape that
# left three `unknown` rows in crux#659): --name-only lists no paths for a
# merge, and history simplification hides the ancestors, so a walk without
# --diff-merges=first-parent leaves the path with no v6 last-touch at all.
git -C "$HIVE3" merge --no-commit --no-ff side
printf 'merged\n' >"$HIVE3/src/crux/m.go"
commit "$HIVE3" '2026-12-04T10:00:00' 'merge side (hand-resolved)'

echo "case: a v6 change that lands only through a merge commit still rows its direction"
run "$CRUX3" "$HIVE3" HEAD
assert_exit 0 "$rc" "merge-delivered divergence alone is not an error"
assert_contains "$out" '| `m.go` | v6-ahead |' "the merge-delivered change rows as v6-ahead, not unknown"
assert_contains "$out" '| `side.go` | v6-only |' "the merged side branch's own file rows as v6-only"
assert_not_contains "$out" '| unknown |' "no row is left directionless"

echo "case: a merge-delivered change older than crux's rows as crux-ahead"
printf 'crux ahead\n' >"$CRUX3/m.go"
commit "$CRUX3" '2026-12-05T10:00:00' 'crux decides after the merge'
run "$CRUX3" "$HIVE3" HEAD
assert_exit 0 "$rc" "crux-ahead divergence alone is not an error"
assert_contains "$out" '| `m.go` | crux-ahead |' "rows as crux-ahead, not unknown"
assert_not_contains "$out" '| unknown |' "no row is left directionless"

# --- scenario D: a missing or unparsable previous report -------------------

echo "case: a missing previous report is a first run, not an error"
run --since "$TMP/does-not-exist.md" "$CRUX" "$HIVE" HEAD
assert_exit 0 "$rc" "missing --since file is tolerated"
assert_contains "$out" 'no previous report at' "says it treated it as a first run"

echo "case: an unparsable previous report is a first run, not an error"
printf 'Someone edited this body by hand.\nNothing here parses as a row.\n' >"$TMP/prose.md"
printf 'three\n' >"$CRUX2/x.go" # a fresh row, so "everything is new" is checkable
commit "$CRUX2" '2026-12-06T10:00:00' 'crux decides again'
run --since "$TMP/prose.md" "$CRUX2" "$HIVE2" HEAD
assert_exit 0 "$rc" "prose --since file is tolerated"
assert_contains "$out" '## New since the last report' "every row reads as new"
assert_contains "$out" '| `x.go` | crux-ahead |' "the fresh row is reported"

# --- scenario E: usage and environment errors -------------------------------

echo "case: usage errors"
run
assert_exit 2 "$rc" "no arguments"
run "$CRUX"
assert_exit 2 "$rc" "one argument"
run --bogus "$CRUX" "$HIVE"
assert_exit 2 "$rc" "unknown option"
run "$TMP" "$HIVE" HEAD
assert_exit 2 "$rc" "crux argument is not a git checkout"
run "$CRUX" "$TMP" HEAD
assert_exit 2 "$rc" "hive argument is not a git checkout"
run "$CRUX" "$HIVE" no-such-ref
assert_exit 2 "$rc" "missing v6 ref"

if [ "$failures" -ne 0 ]; then
  echo "test-v6-drift-report.sh: ${failures} failure(s)" >&2
  exit 1
fi
echo "test-v6-drift-report.sh: all cases passed"
