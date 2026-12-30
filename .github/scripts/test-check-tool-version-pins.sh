#!/usr/bin/env bash
# Exercises check-tool-version-pins.sh against synthetic workflow files: no
# network and no real workflow is used. Each case writes a workflow
# directory, runs the check against it, then asserts the exit status and the
# verdict printed.
#
# The check's job is to fail closed on a floating tool version. In CI it only
# ever sees this repository's own (correct) workflows, so every failure
# branch — a range pin, a `main` pin, a missing input entirely — and the
# parsing edges (quoted values, inline comments, the no-dash step form,
# nested lists inside `with:`) would otherwise run for the first time on the
# day they matter. This test runs them on every change to the script.
#
# Usage: bash .github/scripts/test-check-tool-version-pins.sh   (from the module root)
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${ROOT}/.github/scripts/check-tool-version-pins.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/check-tool-version-pins-test.XXXXXX")"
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
assert_count() {
  local want="$1" got="$2" msg="$3"
  if [ "$want" = "$got" ]; then pass "$msg ($got)"; else bad "$msg (want $want, got $got)"; fi
}

SHA_A=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
SHA_B=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
SHA_C=cccccccccccccccccccccccccccccccccccccccc

# workflow DIR NAME <<heredoc: writes one workflow file into a case directory.
workflow() { mkdir -p "$1" && cat >"$1/$2"; }

# run_check CASE ARGS...  Runs the check, leaves the exit status in RC and
# the combined output in OUT.
run_check() {
  local name="$1"; shift
  (
    bash "$SCRIPT" "$@"
  ) >"$TMP/$name.out" 2>&1
  RC=$?
  OUT="$(cat "$TMP/$name.out")"
}

echo "case: both installer tools pinned to exact versions"
D="$TMP/green"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: sigstore/cosign-installer@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa # v4.1.4
        with:
          cosign-release: v3.1.5
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb # v7.3.0
        with:
          version: v2.20.7
          args: release --clean
        env:
          GITHUB_TOKEN: x
      - name: Summary
        run: echo done
EOF
run_check green "$D"
assert_exit 0 "$RC" "exact pins pass"
assert_contains "$OUT" "tool version pin check OK" "prints the pass verdict"
assert_not_contains "$OUT" "FLOATING-TOOL" "no failure reported"
assert_not_contains "$OUT" "FAILED" "no failure banner"

echo "case: a semver range on goreleaser floats"
D="$TMP/range"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb # v7.3.0
        with:
          version: "~> v2"
          args: release --clean
        env:
          GITHUB_TOKEN: x
EOF
run_check range "$D"
assert_exit 1 "$RC" "a range pin fails"
assert_contains "$OUT" "FLOATING-TOOL" "reports FLOATING-TOOL"
assert_contains "$OUT" "file=$D/release.yml,line=5" "names the file and the uses line"
assert_contains "$OUT" "version is \"~> v2\", not an exact vX.Y.Z pin" "names the floating value"
assert_contains "$OUT" "tool version pin check FAILED" "prints the failure banner"

echo "case: cosign-installer without a cosign-release input"
D="$TMP/no-input"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: sigstore/cosign-installer@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa # v4.1.4
        with:
          install-dir: /tmp
EOF
run_check no-input "$D"
assert_exit 1 "$RC" "a missing input fails"
assert_contains "$OUT" "FLOATING-TOOL" "reports FLOATING-TOOL"
assert_contains "$OUT" "has no cosign-release input" "says the input is missing"
assert_contains "$OUT" "file=$D/release.yml,line=5" "names the file and the uses line"

echo "case: cosign-release main is a moving ref, not a pin"
D="$TMP/main-pin"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: sigstore/cosign-installer@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
        with:
          cosign-release: main
EOF
run_check main-pin "$D"
assert_exit 1 "$RC" "a main pin fails"
assert_contains "$OUT" "cosign-release is \"main\", not an exact vX.Y.Z pin" "names the moving ref"

echo "case: quoted values and inline comments still parse to the pin"
D="$TMP/quoted"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: sigstore/cosign-installer@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
        with:
          cosign-release: 'v3.1.5' # matches the pinned action default
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          version: "v2.20.7" # crux#571
          args: check
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          version: v2.20.7-rc1
          args: check
EOF
run_check quoted "$D"
assert_exit 0 "$RC" "quoted, commented and pre-release pins pass"
assert_not_contains "$OUT" "FLOATING-TOOL" "no failure reported"

echo "case: the no-dash step form (uses under a name key)"
D="$TMP/nodash"
workflow "$D" ci.yml <<'EOF'
on: push
jobs:
  goreleaser-check:
    steps:
      - name: Snapshot build (no publish, no docker, no sign)
        uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          version: "~> v2"
          args: release --snapshot --clean
EOF
run_check nodash "$D"
assert_exit 1 "$RC" "a floating pin in a no-dash step fails"
assert_contains "$OUT" "file=$D/ci.yml,line=6" "names the uses line, not the input line"

echo "case: only the floating step is reported when a pinned one precedes it"
D="$TMP/two-steps"
workflow "$D" ci.yml <<'EOF'
on: push
jobs:
  goreleaser-check:
    steps:
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          version: v2.20.7
          args: check
      - name: Snapshot build
        uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          version: "~> v2"
          args: release --snapshot
EOF
run_check two-steps "$D"
assert_exit 1 "$RC" "the second step alone fails"
assert_contains "$OUT" "file=$D/ci.yml,line=9" "names the second uses line"
assert_count 1 "$(grep -c 'FLOATING-TOOL' <<<"$OUT")" "one FLOATING-TOOL report"

echo "case: a nested list inside with: does not become the step boundary"
D="$TMP/nested-list"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          args:
            - release
            - --clean
          version: v2.20.7
        env:
          GITHUB_TOKEN: x
EOF
run_check nested-list "$D"
assert_exit 0 "$RC" "an input after a nested list is still found"
assert_not_contains "$OUT" "FLOATING-TOOL" "no failure reported"

echo "case: version-like inputs of other actions are not installer tools"
D="$TMP/other-actions"
workflow "$D" ci.yml <<'EOF'
on: push
jobs:
  build:
    steps:
      - uses: actions/setup-go@cccccccccccccccccccccccccccccccccccccccc
        with:
          go-version-file: go.mod
      - uses: example/installer-action@cccccccccccccccccccccccccccccccccccccccc
        with:
          version: latest
      - run: echo "version: floating inside a run block"
      # - uses: goreleaser/goreleaser-action@dddddddddddddddddddddddddddddddddddddddd
      #   version: commented out
EOF
run_check other-actions "$D"
assert_exit 0 "$RC" "other actions and run blocks are ignored"
assert_not_contains "$OUT" "FLOATING-TOOL" "no failure reported"
assert_not_contains "$OUT" "goreleaser" "the commented-out uses line is not read"

echo "case: a run block after a pinned step does not leak into it"
D="$TMP/run-block"
workflow "$D" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: sigstore/cosign-installer@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
        with:
          cosign-release: v3.1.5
      - name: show
        run: |
          echo "cosign-release: not-an-input"
          # version: v0.0.0
EOF
run_check run-block "$D"
assert_exit 0 "$RC" "a pinned step followed by a run block passes"
assert_not_contains "$OUT" "FLOATING-TOOL" "no failure reported"

echo "case: the workflow directory defaults to .github/workflows"
D="$TMP/default-cwd"
workflow "$D/.github/workflows" release.yml <<'EOF'
on: push
jobs:
  release:
    steps:
      - uses: goreleaser/goreleaser-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
        with:
          version: "~> v2"
EOF
OUT="$( cd "$D" && bash "$SCRIPT" 2>&1 )"
RC=$?
assert_exit 1 "$RC" "the default directory is scanned when no argument is given"
assert_contains "$OUT" "file=.github/workflows/release.yml,line=5" "reports the path relative to the default directory"

echo "case: a missing workflow directory is a usage error"
run_check no-dir "$TMP/does-not-exist"
assert_exit 2 "$RC" "a missing directory exits 2"
assert_contains "$OUT" "not found" "says the directory is missing"

echo "case: an empty workflow directory is a pass, not a crash"
D="$TMP/empty"
mkdir -p "$D"
run_check empty "$D"
assert_exit 0 "$RC" "nothing to check passes"
assert_contains "$OUT" "tool version pin check OK" "prints the pass verdict"

echo
if [ "$failures" -eq 0 ]; then
  echo "check-tool-version-pins tests: all passed"
  exit 0
fi
echo "check-tool-version-pins tests: $failures failure(s)"
exit 1
