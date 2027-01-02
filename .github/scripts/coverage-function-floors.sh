#!/usr/bin/env bash
# coverage-function-floors.sh — per-function coverage gate (crux#587).
#
# The per-package gate (coverage-floors.sh) scores one figure per package —
# `go test -cover`'s "NN.N% of statements" — so any number of untested error
# branches can sit inside the tolerated residue (10% at the default 90%
# floor) with the gate green and nothing recording that the residue exists:
# #526 and #527 were found that way, by reading coverprofiles by hand, and
# #587 found the same shape in checkout. This gate scores the same test runs
# one level lower: per function.
#
# Inputs are the -coverprofile artifacts of the rest, agent and libghostty
# Linux lanes. ci.yml uploads them alongside the per-package coverage logs.
# They are merged into a union using the max per-block count, so a block
# that any lane reaches counts as reached. The gate scores the union with
# `go tool cover -func`. A function below its floor fails the gate unless
# .github/function-coverage-baseline.txt carries a measured baseline and
# names the issue tracking the residue.
# A baselined function must still meet its recorded score. Once it reaches
# its floor, or if its key disappears, the gate reports a cleanup hint.
#
# What the union cannot see, by design (crux#587):
#   - Without -coverpkg a test binary instruments only the package under
#     test, so a helper exercised only by other packages' suites (checkout's
#     PrefixMatches, ValidateRepoURL and CanUse, say) reads 0% here. Such
#     functions are baselined with the reason naming the suites that
#     exercise them. -coverpkg itself cannot be used in the lanes: it
#     changes the "coverage: NN.N% of statements" lines to a fraction of
#     all matched packages' statements, which is what the per-package gate
#     parses.
#   - Scoring is per function, not per branch: an unreached error branch
#     inside an otherwise-covered function stays invisible until it drags
#     the function's figure under the floor. The mutation lanes remain the
#     instruments below that.
#
# Functions with no profile blocks at all — empty bodies, the generated
# ProtoMessage stubs — print 0.0% in `go tool cover -func` over a zero
# denominator; they are skipped as "no statements", like the per-package
# gate skips a statements-less package. A block is attributed to a function
# by line interval (the function's start line up to the next function's),
# which is cover's own extent matching approximated; a package-level
# function literal sitting between two functions can lend its statements to
# an empty function above it. That shape is rare, and if it ever bites the
# failure names the function and the baseline entry says why.
#
# One run scores the Linux union only. The darwin legs' profiles are
# uploaded alongside and can be scored the same way once a darwin figure is
# wanted (the #453 pattern: the per-package gate scored Linux alone first).
#
# Usage: .github/scripts/coverage-function-floors.sh <coverprofile>...
#   Run from the module root — `go tool cover` resolves the profiles'
#   import-path file names against it. Each profile is one `go test
#   -coverprofile` artifact. Writes a report to $GITHUB_STEP_SUMMARY when
#   set.
set -euo pipefail

[ "$#" -ge 1 ] || { echo "usage: $0 <coverprofile>..." >&2; exit 2; }
for f in "$@"; do
  [ -s "$f" ] || { echo "::error::$f is missing or empty" >&2; exit 1; }
done

# The default per-function floor. 75 rather than 90: a package can sit well
# above its package floor while one function carries concentrated residue
# (checkout scored 92.2% with appendIndex at 70.0%, crux#587). Raise the
# default, or a package's entry below, when coverage has improved for good;
# never lower one to pass a PR.
THRESHOLD=75

# The next default floor, reported but not enforced (crux#595). Functions
# that meet their floor but score below this one, and carry no baseline
# entry, are listed worst first as the work the raise would need. Once that
# list is empty, or holds only residue with a recorded reason, move
# THRESHOLD up to NEXT_THRESHOLD and pick the next candidate. This report
# never fails the gate.
NEXT_THRESHOLD=80

# Per-package function-floor overrides, keyed like PKG_THRESHOLD in
# coverage-floors.sh (floor_key below is hive's, verbatim).
declare -A PKG_FUNC_THRESHOLD=(
  # (no per-package function-floor overrides yet)
)

# hive's floor_key() from coverage-floors.sh, verbatim. */cmd/* is tested
# first so cmd/crux never resolves to a crux/* key; the module root package
# keys as "crux".
floor_key() {
  case "$1" in
    */cmd/*) echo "cmd/${1##*/}" ;;
    */pkg/*) echo "${1##*/pkg/}" ;;
    */crux/*) echo "crux/${1##*/crux/}" ;;
    */crux) echo "crux" ;;
    *) echo "${1##*/}" ;;
  esac
}

BASELINE_FILE=.github/function-coverage-baseline.txt
[ -f "$BASELINE_FILE" ] || {
  echo "::error::$BASELINE_FILE not found (run from the module root)" >&2
  exit 1
}

# Scratch files in the working directory (the module root in CI); removed on
# exit so a local run leaves the tree clean.
trap 'rm -f func-union-blocks.txt func-union.profile func-cover.txt func-scored.txt' EXIT

# --- Merge the profiles into a union (max per-block count). ----------------
# Fails closed on a profile whose first line is not a mode line, on a mode
# that disagrees with the earlier profiles (-race lanes are atomic; a mixed
# set means the arguments are not what ci.yml writes), on an unparseable
# block line, on the same block carrying two different statement counts
# (impossible at one commit; a rebuild changed underneath the run), and on a
# profile that contributes no blocks at all (a lane that stopped writing its
# profile must not read as everybody else's coverage).
awk '
  function die(msg) { printf "coverage-function-floors: %s\n", msg > "/dev/stderr"; exit 3 }
  FNR == 1 {
    if ($0 !~ /^mode: (set|count|atomic)$/) die("first line of " FILENAME " is not a mode line: " $0)
    if (mode == "") mode = $0
    else if ($0 != mode) die("mode mismatch: " FILENAME " is " $0 " but earlier profiles are " mode)
    seenfile[FILENAME] = 1
    next
  }
  {
    if (NF != 3) die("unparseable profile line in " FILENAME ": " $0)
    if ($1 !~ /\.go:[0-9]+\.[0-9]+,[0-9]+\.[0-9]+$/) die("bad block key in " FILENAME ": " $0)
    if ($2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/) die("non-numeric block fields in " FILENAME ": " $0)
    key = $1; ns = $2 + 0; c = $3 + 0
    blocks[FILENAME]++
    if (key in stmts) {
      if (stmts[key] != ns) die("inconsistent statement count for " key ": " stmts[key] " then " ns)
      if (c > counts[key]) counts[key] = c
    } else {
      stmts[key] = ns; counts[key] = c; nkeys++
    }
  }
  END {
    if (mode == "") die("no mode line read")
    if (nkeys == 0) { print "no coverage blocks parsed from the profiles" > "/dev/stderr"; exit 4 }
    bad = 0
    for (f in seenfile) if (!blocks[f]) { printf "profile %s contributed no blocks\n", f > "/dev/stderr"; bad = 1 }
    if (bad) exit 4
    for (key in stmts) print key, stmts[key], counts[key]
  }
' "$@" | LC_ALL=C sort > func-union-blocks.txt

mode_line="$(sed -n '1p' "$1")"
{ printf '%s\n' "$mode_line"; cat func-union-blocks.txt; } > func-union.profile

# --- Score every function over the union. ----------------------------------
if ! go tool cover -func=func-union.profile > func-cover.txt; then
  echo "::error::go tool cover failed on the merged profile" >&2
  exit 1
fi

# Turn cover's report into the scored list: key <TAB> figure-in-tenths <TAB>
# attributed-statements. The figure is the printed one, so the floor compares
# exactly what a human reading `go tool cover -func` would see (75.0 meets a
# floor of 75; 74.9 does not). The statement count attributes each block to
# the function whose start line is the largest one at or before the block's
# start line — cover's extent matching on line granularity — so a function
# with no attributed blocks is one with no statements and is skipped rather
# than scored at its meaningless 0.0%.
awk '
  # Pass 1: the go tool cover -func report.
  #   path/file.go:LINE: <TAB>funcName<TAB>NN.N%
  NR == FNR {
    if ($1 == "total:") next
    loc = $1
    sub(/:$/, "", loc)
    p = match(loc, /:[0-9]+$/)
    if (p == 0) next
    f = substr(loc, 1, p - 1)
    if (++nf[f] == 1) fileorder[++nfiles] = f
    fline[f, nf[f]] = substr(loc, p + 1) + 0
    fname[f, nf[f]] = $2
    fpct[f, nf[f]] = $3
    next
  }
  # Pass 2: the merged profile blocks: key numStmt count.
  {
    key = $1
    p = match(key, /:[0-9]+\./)
    if (p == 0) next
    f = substr(key, 1, p - 1)
    split(substr(key, p + 1), dot, ".")
    sl = dot[1] + 0
    best = 0; bestline = -1
    for (i = 1; i <= nf[f]; i++) {
      l = fline[f, i]
      if (l <= sl && l > bestline) { bestline = l; best = i }
    }
    if (best > 0) ftot[f, best] += $2 + 0
    # A block before the first function of a file (a package-level
    # function literal) belongs to no function and is dropped.
  }
  END {
    for (fi = 1; fi <= nfiles; fi++) {
      f = fileorder[fi]
      for (i = 1; i <= nf[f]; i++) {
        pct = fpct[f, i]
        sub(/%$/, "", pct)
        split(pct, d, ".")
        frac = 0
        if (2 in d) frac = d[2] + 0
        printf "%s\t%d\t%d\n", f ":" fname[f, i], d[1] * 10 + frac, ftot[f, i] + 0
      }
    }
  }
' func-cover.txt func-union-blocks.txt > func-scored.txt

# --- The baseline: one accepted entry per below-floor function. ------------
#   <import-path>/<file>.go:<funcName> <measured figure>% # <why, and the issue tracking it>
# Entries are keyed by file and function name, so they survive code moving
# within a file; an entry applies to every same-named function in that file
# (two inits, say). Malformed and duplicate lines fail closed: a baseline
# that silently does not match is a gate that silently does not gate.
declare -A BASE_FIG=()
lineno=0
while read -r bkey bfig brest; do
  lineno=$((lineno + 1))
  case "$bkey" in '' | '#'*) continue ;; esac
  case "$bkey" in
    *.go:*) ;;
    *)
      echo "::error::$BASELINE_FILE line $lineno: key must be <import-path>/<file>.go:<funcName>, got: $bkey" >&2
      exit 1
      ;;
  esac
  if ! [[ $bfig =~ ^[0-9]+\.[0-9]%$ ]]; then
    echo "::error::$BASELINE_FILE line $lineno: figure must be NN.N%, got: $bfig" >&2
    exit 1
  fi
  case "$brest" in
    '# '* | '#') ;;
    *)
      echo "::error::$BASELINE_FILE line $lineno: entry must end with \"# <reason naming the tracking issue>\"" >&2
      exit 1
      ;;
  esac
  if [ -n "${BASE_FIG[$bkey]:-}" ]; then
    echo "::error::$BASELINE_FILE line $lineno: duplicate entry for $bkey" >&2
    exit 1
  fi
  BASE_FIG[$bkey]=${bfig%\%}
done < "$BASELINE_FILE"

# --- Score. ------------------------------------------------------------------
declare -A MATCHED=() KEEP_BASELINE=() CLEANUP=() FLOOR_CACHE=()
FAILED=""
REGRESSED=""
PASTE=""
BASELINED=""
HINTS=""
HEADROOM=""
headroom=0
scored=0
passed=0
baselined=0
nostmts=0

while IFS=$'\t' read -r key tenths tot; do
  [ -n "$key" ] || continue
  scored=$((scored + 1))
  if [ "$tot" -eq 0 ]; then
    nostmts=$((nostmts + 1))
    continue
  fi
  dir="${key%/*}"
  if [ -z "${FLOOR_CACHE[$dir]:-}" ]; then
    FLOOR_CACHE[$dir]=${PKG_FUNC_THRESHOLD[$(floor_key "$dir")]:-$THRESHOLD}
  fi
  floor=${FLOOR_CACHE[$dir]}
  base=${BASE_FIG[$key]:-}
  if [ -n "$base" ]; then
    MATCHED[$key]=1
    whole=${base%.*}
    fraction=${base#*.}
    if [ "$tenths" -lt "$((10#$whole * 10 + 10#$fraction))" ]; then
      pct="$(printf '%d.%d' $((tenths / 10)) $((tenths % 10)))"
      KEEP_BASELINE[$key]=1
      REGRESSED="${REGRESSED}${key}: ${pct}% (baselined at ${base}%)\n"
      continue
    fi
  fi
  if [ "$tenths" -lt $((floor * 10)) ]; then
    pct="$(printf '%d.%d' $((tenths / 10)) $((tenths % 10)))"
    if [ -n "$base" ]; then
      KEEP_BASELINE[$key]=1
      baselined=$((baselined + 1))
      BASELINED="${BASELINED}${key}: ${pct}% (floor ${floor}%, baselined at ${base}%)\n"
    else
      FAILED="${FAILED}${key}: ${pct}% (floor ${floor}%)\n"
      PASTE="${PASTE}${key} ${pct}% # TODO: why this residue is acceptable; tracking issue\n"
    fi
  else
    passed=$((passed + 1))
    if [ -n "$base" ]; then
      pct="$(printf '%d.%d' $((tenths / 10)) $((tenths % 10)))"
      CLEANUP[$key]="${key}: ${pct}% (floor ${floor}%) — meets its floor, baseline entry no longer needed"
    elif [ "$floor" -lt "$NEXT_THRESHOLD" ] && [ "$tenths" -lt $((NEXT_THRESHOLD * 10)) ]; then
      pct="$(printf '%d.%d' $((tenths / 10)) $((tenths % 10)))"
      headroom=$((headroom + 1))
      HEADROOM="${HEADROOM}${tenths}\t${key}: ${pct}% (floor ${floor}%, next ${NEXT_THRESHOLD}%)\n"
    fi
  fi
done < func-scored.txt

if [ "$scored" -eq 0 ]; then
  echo "::error::no functions scored from the union profile (go tool cover reported none)" >&2
  exit 1
fi

# Baseline entries nothing matched: renamed, removed, or a function this
# platform's build does not compile. A hint, like the test-skip gate's stale
# entries — but do read them, an entry that matches nothing is not holding
# anything down.
if [ "${#BASE_FIG[@]}" -gt 0 ]; then
  while read -r bkey; do
    if [ -n "${MATCHED[$bkey]:-}" ]; then
      # An entry can cover several same-named functions. Keep it if any
      # instance still relies on it.
      if [ -z "${KEEP_BASELINE[$bkey]:-}" ] && [ -n "${CLEANUP[$bkey]:-}" ]; then
        HINTS="${HINTS}${CLEANUP[$bkey]}\n"
      fi
      continue
    fi
    HINTS="${HINTS}${bkey} (baselined at ${BASE_FIG[$bkey]}%): no scored function matches — renamed, removed, or not compiled on this platform\n"
  done < <(printf '%s\n' "${!BASE_FIG[@]}" | LC_ALL=C sort)
fi

{
  echo "## Per-function coverage (Linux union)"
  echo ""
  echo "${scored} functions scored: ${passed} at or above their floor, ${baselined} baselined, ${nostmts} with no statements (nothing to score)."
  echo ""
  if [ -n "$BASELINED" ]; then
    echo "### Baselined residue"
    echo ""
    echo -e "$BASELINED"
  fi
  if [ -n "$HINTS" ]; then
    echo "### Cleanup hints"
    echo ""
    echo -e "$HINTS"
  fi
  if [ "$headroom" -gt 0 ]; then
    echo "### Below the next floor (${NEXT_THRESHOLD}%, not enforced)"
    echo ""
    noun="functions meet their floor but score"
    [ "$headroom" -eq 1 ] && noun="function meets its floor but scores"
    echo "${headroom} ${noun} below ${NEXT_THRESHOLD}%, worst first. Raising the default floor to ${NEXT_THRESHOLD}% needs tests for these, or a baseline entry with a reason (crux#595)."
    echo ""
    echo -e "$HEADROOM" | LC_ALL=C sort -t $'\t' -k1,1n -k2,2 | cut -f2- | sed '/^$/d'
    echo ""
  else
    echo "No unbaselined function scores below the next floor (${NEXT_THRESHOLD}%): the default floor can be raised."
    echo ""
  fi
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"

if [ -n "$REGRESSED" ]; then
  {
    echo "### Functions below their baseline"
    echo ""
    echo -e "$REGRESSED"
    echo "Restore coverage to at least the recorded baseline."
  } | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
fi

if [ -n "$FAILED" ]; then
  {
    echo "### Functions below their floor"
    echo ""
    echo -e "$FAILED"
  } | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
  echo "FUNCTION COVERAGE GATE FAILED:"
  echo -e "$FAILED"
  echo "Fix the function, or record the accepted residue in $BASELINE_FILE"
  echo "(an entry names its measured figure and the issue tracking it):"
  echo
  echo -e "$PASTE"
  exit 1
fi
if [ -n "$REGRESSED" ]; then
  echo "FUNCTION COVERAGE GATE FAILED"
  exit 1
fi
echo "All scored functions meet their coverage floor or baseline" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
