#!/usr/bin/env bash
# check-conditional-builds.sh - fail-closed accounting for conditionally
# compiled Go files (crux#453).
#
# The coverage floors and the skip gate read the logs of three builds: Linux,
# Linux with -tags libghostty, and darwin. A statement that compiles in none of
# them enters no scored denominator, so no gate sees it. This gate makes that
# visible: every non-test .go file must compile in a scored build, or have a
# justified line in the checked-in baseline. `go list` decides what each build
# compiles, so build lines and GOOS/GOARCH filename suffixes mean here exactly
# what they mean to the lanes.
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
# Exit 0 = all accounted for, 1 = gate failed, 2 = usage, malformed baseline or
# a failed `go list`.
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

root="$(go list -m -f '{{.Dir}}')" && module="$(go list -m)" ||
  { echo "::error::go list -m failed (run from the module root)" >&2; exit 2; }
declare -A compiled=()

# scored_build GOOS GOARCH TAGS PATTERN...: marks the files one scored build
# compiles. CGO is on, as on the native runner that runs the lane.
scored_build() {
  local goos="$1" goarch="$2" tags="$3" files f
  shift 3
  files="$(GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=1 go list -tags "$tags" \
    -f '{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{range .CgoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}' "$@")" ||
    { echo "::error::go list failed for $goos/$goarch tags='$tags'" >&2; exit 2; }
  while IFS= read -r f; do
    [ -z "$f" ] || compiled["${f#"$root"/}"]=1
  done <<<"$files"
}

# The lanes in .github/workflows/ci.yml whose logs the gates read; keep the two
# in step. The libghostty lane tests only the packages listed for it.
scored_build linux amd64 "" ./...
scored_build linux amd64 libghostty "$module"/agent/sessionbackend/... "$module"/agent/tmuxcompat/... "$module"/cmd/crux-tmux/...
scored_build darwin arm64 "" ./...

fail=0
# The go tool ignores testdata, vendor and names starting with . or _.
while IFS= read -r f; do
  f="${f#./}"
  if [ -n "${compiled[$f]:-}" ]; then
    [ -z "${baselined[$f]:-}" ] || echo "hint: $f is scored now; drop its baseline entry"
  elif [ -z "${baselined[$f]:-}" ]; then
    echo "::error file=$f::compiles in no scored build and has no baseline entry in $BASELINE"
    fail=1
  fi
done < <(find . -mindepth 1 \( -name testdata -o -name vendor -o -name '.*' -o -name '_*' \) -prune \
  -o -type f -name '*.go' ! -name '*_test.go' -print | LC_ALL=C sort)

for f in "${!baselined[@]}"; do
  [ -f "$f" ] || echo "hint: baseline entry $f matches no file; remove it"
done

if [ "$fail" -ne 0 ]; then
  echo "conditional-build gate FAILED: see errors above" >&2
  exit 1
fi
echo "conditional-build gate ok"
