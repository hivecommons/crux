#!/usr/bin/env bash
# check-mechanism-deps.sh — the mechanism packages stay dependency-neutral.
#
# The roadmap's dependency rule (runbooks/ROADMAP.md, "Dependency rule")
# says the mechanisms import only the Go standard library. They shipped as
# root packages rather than under core/ (crux#225), so the gate is scoped to
# that shipped layout:
#
#   - effectledger, audit and gate: `go list -deps` over the three packages
#     must list nothing outside the standard library (a path is standard
#     library when its first segment contains no dot) and the module's own
#     packages;
#   - examples/effectdemo: the in-repo consumer may additionally import the
#     mechanism packages (effectledger, audit, gate, sandbox) and nothing
#     else of this module — an import of any other crux package means the
#     example stopped being a mechanism consumer. Two checks hold that line:
#     the example's own import blocks may name only the standard library and
#     the allowed mechanism packages, and its full dependency closure may
#     add nothing beyond what those mechanism packages already bring with
#     them (the sandbox Profile types ride on the host runtime package, so
#     importing that mechanism carries its baggage; that is the mechanism's,
#     not the example's, choice);
#   - sandbox/profile.go: the mechanism inside sandbox is that one file, so
#     the gate checks its import block directly — every import must be
#     standard library. The rest of the sandbox package is the host runtime
#     (openshell, grpc, substrate adapters) and is out of scope; importing
#     any of it from profile.go would fail here.
#
# "No Hive package anywhere in this module" is already enforced by the
# "Module is standalone" step of the build job, which greps for hive imports
# across the tree; this gate does not repeat it.
#
# The scoped targets are overridable (MECH_PKGS, EXAMPLE_PKGS, MECH_FILE,
# MECH_ALLOW) so the self-test can run the gate against synthetic modules.
#
# Usage: .github/scripts/check-mechanism-deps.sh   (from the module root)
#   Exit 0 = pass, 1 = non-neutral dependency found, 2 = usage error.
set -euo pipefail

MECH_PKGS="${MECH_PKGS:-effectledger audit gate}"
EXAMPLE_PKGS="${EXAMPLE_PKGS:-examples/effectdemo}"
MECH_FILE="${MECH_FILE:-sandbox/profile.go}"
# Own-module packages the example consumer may import (space separated,
# relative to the module root).
MECH_ALLOW="${MECH_ALLOW:-effectledger audit gate sandbox}"

[ -f go.mod ] || { echo "::error::run from the module root (go.mod not found)" >&2; exit 2; }
[ -f "$MECH_FILE" ] || { echo "::error::mechanism file $MECH_FILE not found" >&2; exit 2; }

MODULE="$(awk '$1 == "module" { print $2; exit }' go.mod)"
[ -n "$MODULE" ] || { echo "::error::cannot read module path from go.mod" >&2; exit 2; }

# go list as the module resolves itself, never through a workspace.
go_deps() {
  GOWORK=off GOFLAGS='' go list -deps "$@"
}

# pkgs_of <space-separated list> — "./pkg" arguments for go list.
pkgs_of() {
  local p
  for p in $1; do
    printf './%s\n' "$p"
  done
}

# deps_of <pkg...> — dep list on stdout, or a loud usage-error exit. Without
# this a broken package (unparsable, missing import) would die silently under
# set -e/pipefail with go's message swallowed by the 2>/dev/null below.
deps_of() {
  local out rc=0
  out="$(go_deps "$@" 2>&1)" || rc=$?
  if [ "$rc" -ne 0 ]; then
    echo "::error::go list -deps failed for $* (exit $rc): ${out}" >&2
    exit 2
  fi
  printf '%s\n' "$out"
}

status=0

# Own-module packages the example consumer may import, as import paths.
allow=""
for p in $MECH_ALLOW; do
  allow="$allow $MODULE/$p"
done
# The example packages themselves also appear in their own dep list.
self=""
for p in $EXAMPLE_PKGS; do
  self="$self $MODULE/$p"
done

# What the allowed mechanism packages bring with them. The sandbox Profile
# types ride on the host runtime package (runbooks/ROADMAP.md, "Dependency
# rule"), so importing that mechanism carries own-module and third-party
# packages the example did not choose; those are tolerated in the example's
# dep closure below. What the example DIRECTLY imports is held to the allow
# list by the import-block check after it, so the closure cannot smuggle a
# non-mechanism import into the consumer.
mapfile -t closure_args < <(pkgs_of "$MECH_ALLOW")
mech_closure="$(deps_of "${closure_args[@]}" | tr '\n' ' ')"

# The example consumer: standard library, itself, and whatever the allowed
# mechanism packages bring with them — nothing else.
mapfile -t example_args < <(pkgs_of "$EXAMPLE_PKGS")
example_bad="$(
  deps_of "${example_args[@]}" |
    awk -F/ -v allow="$allow $self $mech_closure" '
      BEGIN { n = split(allow, a, " ") }
      $1 !~ /\./ { next }                     # standard library
      { for (i = 1; i <= n; i++) if ($0 == a[i]) next }
      { print }
    '
)"
if [ -n "$example_bad" ]; then
  status=1
  while IFS= read -r dep; do
    echo "::error::${EXAMPLE_PKGS}: non-mechanism dependency ${dep}" >&2
  done <<<"$example_bad"
fi

# The example's own import blocks: standard library plus the allowed
# mechanism packages only. The closure above tolerates what a mechanism
# brings with it; an import the example writes itself must name a mechanism.
example_imports=0
for p in $EXAMPLE_PKGS; do
  while IFS= read -r -d '' f; do
    bad="$(
      {
        sed -n '/^import (/,/^)$/p' "$f"
        grep -E '^[[:space:]]*import[[:space:]]*([._[:alpha:]][[:alnum:]_]*[[:space:]]*)?"' "$f" || true
      } |
        grep -oE '"[^"]+"' | tr -d '"' |
        awk -F/ -v allow="$allow" '
          BEGIN { n = split(allow, a, " ") }
          $1 !~ /\./ { next }                   # standard library
          { for (i = 1; i <= n; i++) if ($0 == a[i]) next }
          { print }
        '
    )"
    if [ -n "$bad" ]; then
      example_imports=1
      while IFS= read -r dep; do
        echo "::error::${p}: non-mechanism import ${dep} in ${f}" >&2
      done <<<"$bad"
    fi
  done < <(find "$p" -type f -name '*.go' ! -name '*_test.go' -print0)
done
if [ "$example_imports" -ne 0 ]; then
  status=1
fi

# The mechanism packages themselves: stdlib and own module only.
mapfile -t mech_args < <(pkgs_of "$MECH_PKGS")
mech_bad="$(
  deps_of "${mech_args[@]}" |
    awk -F/ -v m="${MODULE}/" '$1 ~ /\./ && index($0, m) != 1 { print }'
)"
if [ -n "$mech_bad" ]; then
  status=1
  while IFS= read -r dep; do
    echo "::error::${MECH_PKGS}: non-stdlib dependency ${dep}" >&2
  done <<<"$mech_bad"
fi

# The sandbox mechanism file: its import block must be standard library only.
file_bad="$(
  {
    sed -n '/^import (/,/^)$/p' "$MECH_FILE"
    grep -E '^[[:space:]]*import[[:space:]]*"' "$MECH_FILE" || true
  } |
    grep -oE '"[^"]+"' | tr -d '"' |
    awk -F/ '$1 ~ /\./ { print }'
)"
if [ -n "$file_bad" ]; then
  status=1
  while IFS= read -r dep; do
    echo "::error::${MECH_FILE}: non-stdlib import ${dep}" >&2
  done <<<"$file_bad"
fi

if [ "$status" -eq 0 ]; then
  echo "mechanism deps: ok (${MECH_PKGS}; ${EXAMPLE_PKGS}; ${MECH_FILE})"
fi
exit "$status"
