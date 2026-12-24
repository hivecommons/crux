#!/usr/bin/env bash
# check-neutral-vocabulary.sh — the mechanism packages stay domain-neutral.
#
# The roadmap's genericity rules (runbooks/ROADMAP.md, "Genericity rules as
# enforceable policy") ban Hive vocabulary from the four mechanisms. They
# shipped as root packages rather than under core/ (crux#225), so this gate
# scans the non-test source of that shipped surface:
#
#   - the effectledger, audit and gate packages;
#   - sandbox/profile.go, the Profile mechanism (the rest of sandbox is the
#     host-facing runtime and deliberately out of scope);
#   - examples/effectdemo, the in-repo non-Hive consumer.
#
# The banned tokens are kick, clank, acmm, lane, stage, spoke and hive,
# matched case-insensitively as substrings, so compounds cannot evade the
# gate: HiveConfig, Kickoff and AuditAgentKicked all fail (the roadmap's
# original word-boundary sketch would have let them through). Two
# exemptions keep the gate honest rather than noisy:
#
#   - comment lines are skipped — issue references such as
#     hivecommons/hive#123 live there, not in the API;
#   - lines containing this module's own import path are skipped, because
#     the path itself is github.com/hivecommons/crux.
#
# Everything else on a code line is in scope: identifiers, struct field
# names and string literals alike, which is stricter than the roadmap's
# original "exported API surface" — a leaked word anywhere in a mechanism's
# non-test source fails, not only in an exported name.
#
# The scoped surface is clean today, so there is no baseline file: the
# allowance is zero and the gate can only fail on new vocabulary. Words
# elsewhere in the tree (hivecap, kick.go, lanes/, the rest of sandbox)
# stay out of scope until their package is brought under the gate.
#
# Usage: .github/scripts/check-neutral-vocabulary.sh [file...]
#   Run from the module root. With arguments, scans exactly those files
#   (the self-test uses this to exercise the gate on synthetic trees);
#   with none, discovers the shipped mechanism surface above. Exit 0 =
#   pass, 1 = banned token found, 2 = usage error or missing file.
set -euo pipefail

BANNED='kick|clank|acmm|lane|stage|spoke|hive'

# The module's own import path: derived from go.mod when present (synthetic
# trees in the self-test have none), with the real path as the default.
MODULE_PATH="github.com/hivecommons/crux"
if [ -f go.mod ]; then
  m="$(awk '$1 == "module" { print $2; exit }' go.mod)"
  [ -n "$m" ] && MODULE_PATH="$m"
fi

# The shipped mechanism surface, relative to the module root.
mechanism_files() {
  find effectledger audit gate examples/effectdemo \
    -type f -name '*.go' ! -name '*_test.go' | LC_ALL=C sort
  printf '%s\n' sandbox/profile.go
}

if [ "$#" -gt 0 ]; then
  [ -f "$1" ] || { echo "::error::file not found: $1" >&2; exit 2; }
else
  # One argument per discovered file; paths in this tree have no spaces,
  # but mapfile keeps that a property of the code, not of the tree.
  mapfile -t discovered < <(mechanism_files)
  set -- "${discovered[@]}"
fi

status=0
count=0
for f in "$@"; do
  [ -f "$f" ] || { echo "::error::file not found: $f" >&2; exit 2; }
  count=$((count + 1))
  # Number lines before filtering so a hit reports its real file line; skip
  # comment-only lines and lines naming this module's own import path. A
  # code line still scans in full, inline comment included — over-strict is
  # the safe direction for a vocabulary gate.
  hits="$(
    awk '/^[[:space:]]*\/\// { next } { printf "%d\t%s\n", NR, $0 }' "$f" |
      grep -vF "$MODULE_PATH" |
      grep -iE "(${BANNED})" || true
  )"
  if [ -n "$hits" ]; then
    status=1
    while IFS=$'\t' read -r num text; do
      echo "::error file=$f::${f}:${num}: banned vocabulary: ${text}" >&2
    done <<<"$hits"
  fi
done

if [ "$status" -eq 0 ]; then
  echo "neutral vocabulary: ok (${count} files scanned)"
fi
exit "$status"
