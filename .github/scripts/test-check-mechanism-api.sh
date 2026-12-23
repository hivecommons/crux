#!/usr/bin/env bash
# Exercises check-mechanism-api.sh against a synthetic repository: each
# case commits (or just edits) throwaway Go packages in a throwaway git
# repo with its own tag and changelog, runs the gate with MECH_PKGS,
# MECH_FILES and CHANGELOG pointed at the synthetic layout, and asserts
# the exit status and the message it prints.
#
# On the real tree the gate only ever passes, so every failure branch (an
# unrecorded addition, an unrecorded removal, an in-place change, an
# addition recorded only under a stale release section, an entry naming
# the wrong surface, a deleted Unreleased section, a package that did not
# exist at the tag, go doc failing on broken source, no tag to compare
# against, a missing changelog) would otherwise run for the first time on
# the day it matters. The passing branches matter just as much: a
# comment-only edit must not trip the gate, a recorded addition and a
# recorded breaking change must pass, and an entry under a release newer
# than the tag must count as a record.
#
# Usage: bash .github/scripts/test-check-mechanism-api.sh
#   (from anywhere; needs the go toolchain and git, offline)
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${ROOT}/.github/scripts/check-mechanism-api.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/mechanism-api-test.XXXXXX")"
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
assert_exit() {
  local want="$1" got="$2" msg="$3"
  if [ "$want" = "$got" ]; then pass "$msg (exit $got)"; else bad "$msg (want exit $want, got exit $got)"; fi
}

REPO="$TMP/repo"
git init -q "$REPO"
git -C "$REPO" config user.email tester@example.com
git -C "$REPO" config user.name "Gate Selftest"
git -C "$REPO" config commit.gpgsign false

out="" rc=0
GATE_CHANGELOG=""
run_gate() {
  out="$(
    cd "$REPO" &&
      env MECH_PKGS="mech mech2" MECH_FILES="sbx/profile.go" \
        CHANGELOG="${GATE_CHANGELOG:-API-CHANGELOG.md}" API_TAG="" bash "$SCRIPT" 2>&1
  )" && rc=0 || rc=$?
}

reset_tree() {
  git -C "$REPO" checkout -- .
  rm -rf "$REPO/mech2"
}

# add_section <heading> — a release section before Unreleased (which stays
# last, so plain appends land under it).
add_section() {
  awk -v h="## $1" '
    !done && /^## Unreleased/ { print h; print ""; done = 1 }
    { print }
  ' "$REPO/API-CHANGELOG.md" >"$REPO/API-CHANGELOG.md.new" && mv "$REPO/API-CHANGELOG.md.new" "$REPO/API-CHANGELOG.md"
}

# entry_under <heading> <text> — the text right after that exact heading.
entry_under() {
  awk -v h="## $1" -v e="$2" '
    !done && $0 == h { print; print e; done = 1; next }
    { print }
  ' "$REPO/API-CHANGELOG.md" >"$REPO/API-CHANGELOG.md.new" && mv "$REPO/API-CHANGELOG.md.new" "$REPO/API-CHANGELOG.md"
}

# The synthetic module: go.mod, one package surface (mech), one file
# surface (sbx/profile.go) and a second package slot (mech2) that does not
# exist at the tag.
mkdir -p "$REPO/mech" "$REPO/sbx"
cat >"$REPO/go.mod" <<'EOF'
module example.com/synth

go 1.21
EOF
cat >"$REPO/mech/mech.go" <<'EOF'
// Package mech is a synthetic mechanism.
package mech

import "errors"

// ErrThing is a sentinel.
var ErrThing = errors.New("mech: thing")

// F does thing one.
//
// A doc comment edit must not trip the API gate.
func F() error { return ErrThing }

// S is a struct.
type S struct {
	// A is a field with a comment.
	A int
	B string // and a trailing comment
}
EOF
cat >"$REPO/sbx/profile.go" <<'EOF'
// Package sbx is a synthetic profile mechanism.
package sbx

import "time"

// P is a profile.
type P struct {
	Name    string
	Timeout time.Duration
}

// Run runs p.
func (p P) Run() error { return nil }
EOF
cat >"$REPO/API-CHANGELOG.md" <<'EOF'
# Synthetic changelog

## Unreleased

- None yet.
EOF

git -C "$REPO" add -A
git -C "$REPO" commit -q -m "synthetic module"
S0="$(git -C "$REPO" rev-parse HEAD)"
git -C "$REPO" tag v1.0.0

echo "unchanged since the tag:"
run_gate
assert_exit 0 "$rc" "clean tree passes"
assert_contains "$out" "mechanism api: ok" "clean tree reports ok"

echo "comment-only edits:"
sed -i 's/F does thing one\./F does thing one, edited./; s/A doc comment edit must not trip the API gate\./Edited doc prose./; s|B string // and a trailing comment|B string // another note|' "$REPO/mech/mech.go"
run_gate
assert_exit 0 "$rc" "comment-only edit passes"
reset_tree

echo "unrecorded addition:"
cat >>"$REPO/mech/mech.go" <<'EOF'

// G does thing two.
func G() error { return nil }
EOF
run_gate
assert_exit 1 "$rc" "unrecorded addition fails"
assert_contains "$out" "func G() error" "failure names the added declaration"
assert_contains "$out" "not recorded" "failure says the addition is unrecorded"

echo "recorded addition:"
entry_under Unreleased '- `mech`: `func G() error`'
run_gate
assert_exit 0 "$rc" "recorded addition passes"
git -C "$REPO" add -A
git -C "$REPO" commit -q -m "add G, recorded"

echo "unrecorded removal:"
sed -i '/^\/\/ F does thing one\./,/^func F() error { return ErrThing }$/d' "$REPO/mech/mech.go"
run_gate
assert_exit 1 "$rc" "unrecorded removal fails"
assert_contains "$out" "func F() error" "failure names the removed declaration"
assert_contains "$out" "removed or changed" "failure calls it a removal"

echo "recorded breaking change:"
entry_under Unreleased '- `mech` (breaking): `func F() error`'
run_gate
assert_exit 0 "$rc" "recorded breaking change passes"
assert_contains "$out" "recorded breaking change" "breaking change is reported as recorded"
reset_tree

echo "in-place change:"
sed -i 's/^func F() error { return ErrThing }$/func F(i int) error { return ErrThing }/' "$REPO/mech/mech.go"
run_gate
assert_exit 1 "$rc" "in-place change fails"
assert_contains "$out" "func F() error" "failure names the released line"
reset_tree

echo "package that did not exist at the tag:"
mkdir -p "$REPO/mech2"
cat >"$REPO/mech2/mech2.go" <<'EOF'
// Package mech2 is newer than the tag.
package mech2

// H counts.
func H() int { return 1 }
EOF
run_gate
assert_exit 1 "$rc" "new package's API needs recording"
assert_contains "$out" "func H() int" "failure names the new package's declaration"
entry_under Unreleased '- `mech2`: `func H() int`'
run_gate
assert_exit 0 "$rc" "recorded new package passes"
reset_tree

echo "entry under a stale release section:"
cat >>"$REPO/mech/mech.go" <<'EOF'

// K does thing three.
func K() int { return 3 }
EOF
add_section v1.0.0
entry_under v1.0.0 '- `mech`: `func K() int`'
run_gate
assert_exit 1 "$rc" "an entry under the tagged release itself does not count"

echo "entry under a newer release section:"
add_section v1.1.0
entry_under v1.1.0 '- `mech`: `func K() int`'
run_gate
assert_exit 0 "$rc" "an entry under a release newer than the tag counts"
reset_tree

echo "entry naming the wrong surface:"
cat >>"$REPO/mech/mech.go" <<'EOF'

// K does thing three.
func K() int { return 3 }
EOF
entry_under Unreleased '- `other`: `func K() int`'
run_gate
assert_exit 1 "$rc" "an entry naming another surface does not count"
assert_contains "$out" "func K() int" "failure names the unrecorded declaration"
reset_tree

echo "missing Unreleased section:"
sed -i '/^## Unreleased$/d' "$REPO/API-CHANGELOG.md"
run_gate
assert_exit 1 "$rc" "deleted Unreleased section fails"
assert_contains "$out" 'no "## Unreleased" section' "failure names the missing section"
reset_tree

echo "struct field addition:"
sed -i 's/^\tTimeout time.Duration$/\tTimeout time.Duration\n\tCPUs int/' "$REPO/sbx/profile.go"
run_gate
assert_exit 1 "$rc" "field addition needs recording"
assert_contains "$out" "CPUs int" "failure names the added field"
entry_under Unreleased '- `sbx/profile.go`: `CPUs int`'
run_gate
assert_exit 0 "$rc" "recorded field addition passes"
reset_tree

echo "in-place change recorded only as an addition:"
sed -i 's/^\tA int$/\tA int64/' "$REPO/mech/mech.go"
entry_under Unreleased '- `mech`: `A int64`'
run_gate
assert_exit 1 "$rc" "an addition entry does not record the released line it replaced"
assert_contains "$out" "removed or changed" "failure calls it a removal"
entry_under Unreleased '- `mech` (breaking): `A int`'
run_gate
assert_exit 0 "$rc" "the in-place change passes once the released line is recorded"
assert_contains "$out" "recorded breaking change" "breaking change is reported as recorded"
reset_tree

echo "broken source:"
echo "this is not go" >>"$REPO/mech/mech.go"
run_gate
assert_exit 2 "$rc" "broken source is a usage error, not a diff"
assert_contains "$out" "go doc failed" "failure names go doc"
reset_tree

echo "no tag to compare against:"
git -C "$REPO" tag -d v1.0.0 >/dev/null
run_gate
assert_exit 2 "$rc" "missing tag is a usage error"
assert_contains "$out" "no v* tag" "failure names the missing tag"
git -C "$REPO" tag v1.0.0 "$S0"

echo "missing changelog:"
GATE_CHANGELOG="no-such-file.md"
run_gate
assert_exit 2 "$rc" "missing changelog is a usage error"
assert_contains "$out" "not found" "failure names the changelog"
GATE_CHANGELOG=""

echo
if [ "$failures" -eq 0 ]; then
  echo "mechanism api self-test: all cases passed"
else
  echo "mechanism api self-test: ${failures} failure(s)"
fi
exit "$failures"
