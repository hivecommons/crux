#!/usr/bin/env bash
# Exercises check-mechanism-deps.sh against synthetic Go modules: each case
# builds a throwaway module (plus, where needed, a second module reached
# through a replace directive, so no network is required) and runs the gate
# there with MECH_PKGS / EXAMPLE_PKGS / MECH_FILE / MECH_ALLOW pointed at
# the synthetic layout.
#
# On the real tree the gate only ever passes, so every failure branch (an
# external dependency in a mechanism package, a non-mechanism own-module
# import in the example consumer, a non-stdlib import in the sandbox
# mechanism file, missing targets) would otherwise run for the first time
# on the day it matters.
#
# Usage: bash .github/scripts/test-check-mechanism-deps.sh
#   (from anywhere; needs the go toolchain on PATH, offline)
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${ROOT}/.github/scripts/check-mechanism-deps.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/mechanism-deps-test.XXXXXX")"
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
run() { # run <env assignments...> -- : env is set via the env command per case
  out="$(cd "$case_dir" && env "$@" bash "$SCRIPT" 2>&1)" && rc=0 || rc=$?
}

# new_module <dir> <module-path>: a module with a stdlib-only mechanism
# package (mech/), a mechanism package the example may import (allow/) and
# an example consumer (ex/) importing both.
new_module() {
  local dir="$1" mod="$2"
  mkdir -p "$dir/mech" "$dir/allow" "$dir/other" "$dir/ex"
  cat >"$dir/go.mod" <<EOF
module ${mod}

go 1.21
EOF
  cat >"$dir/mech/mech.go" <<'EOF'
package mech

import "fmt"

func Hello() string { return fmt.Sprint("hello") }
EOF
  cat >"$dir/allow/allow.go" <<'EOF'
package allow

import "strings"

func Upper(s string) string { return strings.ToUpper(s) }
EOF
  cat >"$dir/other/other.go" <<'EOF'
package other

import "os"

func Name() string { return os.Args[0] }
EOF
  cat >"$dir/mech.go" <<'EOF'
package root

import (
	"context"
)
EOF
  cat >"$dir/ex/main.go" <<EOF
package main

import (
	"fmt"

	"${mod}/allow"
	"${mod}/mech"
)

func main() { fmt.Println(mech.Hello(), allow.Upper("x")) }
EOF
}

# The synthetic equivalent of the real defaults: mechanisms = mech, the
# example = ex, and the example may import mech and allow.
ENV_DEFAULTS=(MECH_PKGS=mech EXAMPLE_PKGS=ex MECH_FILE=mech.go MECH_ALLOW="mech allow")

echo "case: stdlib-only mechanisms and a mechanism-only consumer pass"
case_dir="$TMP/pass"; new_module "$case_dir" example.com/m
run "${ENV_DEFAULTS[@]}"
assert_exit 0 "$rc" "neutral module passes"
assert_contains "$out" "mechanism deps: ok (mech; ex; mech.go)" "prints the ok line"

echo "case: an external dependency in a mechanism package fails"
case_dir="$TMP/external"
new_module "$case_dir" example.com/m
mkdir -p "$TMP/extmod"
cat >"$TMP/extmod/go.mod" <<'EOF'
module example.org/ext

go 1.21
EOF
cat >"$TMP/extmod/ext.go" <<'EOF'
package ext

func Answer() int { return 42 }
EOF
cat >>"$case_dir/go.mod" <<EOF
require example.org/ext v0.0.0
replace example.org/ext => $TMP/extmod
EOF
cat >"$case_dir/mech/mech.go" <<'EOF'
package mech

import "example.org/ext"

func Hello() string { return ext.Answer() }
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "external dependency fails"
assert_contains "$out" "::error::mech: non-stdlib dependency example.org/ext" "names the dependency"

echo "case: a non-mechanism own-module import in the consumer fails"
case_dir="$TMP/ownmodule"; new_module "$case_dir" example.com/m
cat >"$case_dir/ex/main.go" <<EOF
package main

import (
	"fmt"

	"example.com/m/mech"
	"example.com/m/other"
)

func main() { fmt.Println(mech.Hello(), other.Name()) }
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "non-mechanism own-module import fails"
assert_contains "$out" "::error::ex: non-mechanism dependency example.com/m/other" "names the dependency"
assert_not_contains "$out" "example.com/m/mech" "the allowed mechanism import is not named"

# riding_module <dir> <module-path>: like new_module, but the permitted
# mechanism package allow/ rides on other/ and an external module, the way
# the sandbox Profile types ride on the host runtime package. The example
# still imports only mech and allow.
riding_module() {
  local dir="$1" mod="$2"
  new_module "$dir" "$mod"
  mkdir -p "$TMP/extmod-riding"
  cat >"$TMP/extmod-riding/go.mod" <<'EOF'
module example.org/rider

go 1.21
EOF
  cat >"$TMP/extmod-riding/rider.go" <<'EOF'
package rider

func Suffix() string { return "!" }
EOF
  cat >>"$dir/go.mod" <<EOF
require example.org/rider v0.0.0
replace example.org/rider => $TMP/extmod-riding
EOF
  cat >"$dir/allow/allow.go" <<EOF
package allow

import (
	"strings"

	"example.org/rider"
	"${mod}/other"
)

func Upper(s string) string { return strings.ToUpper(s) + other.Name() + rider.Suffix() }
EOF
}

echo "case: a mechanism the example imports brings its own baggage"
case_dir="$TMP/closure"; riding_module "$case_dir" example.com/m
run "${ENV_DEFAULTS[@]}"
assert_exit 0 "$rc" "the mechanism's own dependencies are tolerated"
assert_contains "$out" "mechanism deps: ok (mech; ex; mech.go)" "prints the ok line"

echo "case: the example may not import what the closure merely brings"
case_dir="$TMP/direct"; riding_module "$case_dir" example.com/m
cat >"$case_dir/ex/main.go" <<EOF
package main

import (
	"fmt"

	"example.com/m/allow"
	"example.com/m/other"
)

func main() { fmt.Println(allow.Upper("x"), other.Name()) }
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "a direct import of the baggage fails"
assert_contains "$out" "::error::ex: non-mechanism import example.com/m/other in ex/main.go" "names the import"
assert_not_contains "$out" "non-mechanism dependency" "the closure itself is not named"

echo "case: a renamed single-line import of the baggage fails too"
case_dir="$TMP/renamed"; riding_module "$case_dir" example.com/m
cat >"$case_dir/ex/main.go" <<EOF
package main

import "fmt"
import "example.com/m/allow"
import o "example.com/m/other"

func main() { fmt.Println(allow.Upper("x"), o.Name()) }
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "a renamed single-line import of the baggage fails"
assert_contains "$out" "::error::ex: non-mechanism import example.com/m/other in ex/main.go" "names the renamed import"

echo "case: a blank single-line import of the baggage fails too"
case_dir="$TMP/blank"; riding_module "$case_dir" example.com/m
cat >"$case_dir/ex/main.go" <<EOF
package main

import "fmt"
import "example.com/m/allow"
import _ "example.com/m/other"

func main() { fmt.Println(allow.Upper("x")) }
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "a blank single-line import of the baggage fails"
assert_contains "$out" "::error::ex: non-mechanism import example.com/m/other in ex/main.go" "names the blank import"

echo "case: a non-stdlib import in the mechanism file fails"
case_dir="$TMP/mechfile"; new_module "$case_dir" example.com/m
cat >"$case_dir/mech.go" <<EOF
package root

import (
	"context"

	"example.com/m/other"
)
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "non-stdlib mechanism-file import fails"
assert_contains "$out" "::error::mech.go: non-stdlib import example.com/m/other" "names the import"

echo "case: a single-line import in the mechanism file is scanned too"
case_dir="$TMP/singleimport"; new_module "$case_dir" example.com/m
cat >"$case_dir/mech.go" <<EOF
package root

import "example.org/ext"
EOF
run "${ENV_DEFAULTS[@]}"
assert_exit 1 "$rc" "single-line non-stdlib import fails"
assert_contains "$out" "::error::mech.go: non-stdlib import example.org/ext" "names the import"

echo "case: a missing mechanism file is a usage error"
case_dir="$TMP/missing"; new_module "$case_dir" example.com/m
run MECH_PKGS=mech EXAMPLE_PKGS=ex MECH_FILE=nope.go MECH_ALLOW="mech allow"
assert_exit 2 "$rc" "missing mechanism file exits 2"
assert_contains "$out" "mechanism file nope.go not found" "names the file"

echo "case: the real tree passes"
out="$(cd "$ROOT" && bash "$SCRIPT" 2>&1)" && rc=0 || rc=$?
assert_exit 0 "$rc" "the shipped mechanism surface is dependency-neutral"
assert_contains "$out" "mechanism deps: ok" "prints the ok line"

if [ "$failures" -ne 0 ]; then
  echo "test-check-mechanism-deps.sh: ${failures} failure(s)" >&2
  exit 1
fi
echo "test-check-mechanism-deps.sh: all cases passed"
