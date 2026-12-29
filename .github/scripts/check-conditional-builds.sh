#!/usr/bin/env bash
# check-conditional-builds.sh - fail-closed accounting for conditionally
# compiled Go files (crux#453).
#
# The coverage floors and the skip gate read only Linux logs (default build
# and the libghostty-tagged build). A statement that compiles in neither
# build enters no scored denominator, so no gate sees it. This gate makes that
# visible: every non-test .go file carrying a build constraint (a //go:build
# line or a _darwin/_windows/... filename suffix) must either compile in a
# scored build, or have a justified line in the checked-in baseline.
#
#   - a file that compiles in a scored build needs nothing;
#   - an unscored file with no baseline entry FAILS: score it (feed its lane's
#     log to the gates) or baseline it with the reason;
#   - a baseline entry whose file is gone or is now scored is a cleanup hint,
#     not a failure.
#
# Baseline format (.github/conditional-build-baseline.txt), one per line:
#   <path> # <justification>
# Blank lines and whole-line # comments are ignored; sorted LC_ALL=C.
#
# Usage: .github/scripts/check-conditional-builds.sh   (run from the module root)
# Exit 0 = all accounted for, 1 = gate failed, 2 = usage or malformed baseline.
set -euo pipefail

BASELINE=".github/conditional-build-baseline.txt"
[ -f "$BASELINE" ] || { echo "::error::baseline $BASELINE not found" >&2; exit 2; }

declare -A baselined=()
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in '' | '#'*) continue ;; esac
  case "$line" in
    *' # '*) ;;
    *) echo "::error::baseline line lacks a ' # ' justification: $line" >&2; exit 2 ;;
  esac
  baselined["${line%% *}"]=1
done <"$BASELINE"

# scored FILE: succeeds when the file compiles in a Linux default build or the
# Linux libghostty-tagged build, the only builds whose logs the gates consume.
scored() {
  local f="$1" base expr
  base="$(basename "$f" .go)"
  case "$base" in
    *_darwin | *_windows | *_freebsd | *_netbsd | *_openbsd | *_plan9 | *_solaris | *_js | *_wasip1) return 1 ;;
  esac
  expr="$(grep -m1 '^//go:build ' "$f" || true)"
  [ -n "$expr" ] || return 0
  expr="${expr#//go:build }"
  local gh
  for gh in 0 1; do
    local e
    e="$(sed -E 's/[A-Za-z_][A-Za-z0-9_.]*/ & /g' <<<"$expr" |
      awk -v gh="$gh" '{ for (i = 1; i <= NF; i++) { t = $i
        if (t == "linux" || t == "unix") $i = 1
        else if (t == "libghostty") $i = gh
        else if (t ~ /^[A-Za-z_]/) $i = 0 } print }')"
    if [ "$(( e ))" -ne 0 ] 2>/dev/null; then return 0; fi
  done
  return 1
}

fail=0
declare -A seen=()
while IFS= read -r f; do
  f="${f#./}"
  base="$(basename "$f" .go)"
  constrained=0
  grep -q '^//go:build ' "$f" && constrained=1
  case "$base" in *_darwin | *_windows | *_freebsd | *_netbsd | *_openbsd | *_plan9 | *_solaris | *_js | *_wasip1) constrained=1 ;; esac
  [ "$constrained" -eq 1 ] || continue
  seen["$f"]=1
  if scored "$f"; then
    [ -z "${baselined[$f]:-}" ] || echo "hint: $f is scored now; drop its baseline entry"
  elif [ -z "${baselined[$f]:-}" ]; then
    echo "::error file=$f::compiles in no scored build and has no baseline entry in $BASELINE"
    fail=1
  fi
done < <(find . -name '*.go' ! -name '*_test.go' ! -path './.git/*' ! -path './vendor/*' | LC_ALL=C sort)

for f in "${!baselined[@]}"; do
  [ -n "${seen[$f]:-}" ] || echo "hint: baseline entry $f matches no constrained file; remove it"
done

if [ "$fail" -ne 0 ]; then
  echo "conditional-build gate FAILED: see errors above" >&2
  exit 1
fi
echo "conditional-build gate ok"
