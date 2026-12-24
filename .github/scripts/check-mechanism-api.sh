#!/usr/bin/env bash
# check-mechanism-api.sh — the additive-only versioning promise, enforced.
#
# runbooks/ROADMAP.md ("Additive-only versioning" and "The stability bar")
# promises that the four mechanism packages — effectledger, audit, gate
# and the Profile types in sandbox/profile.go — never remove or change a
# released exported symbol outside a major-version decision, and that
# every addition and removal is recorded in runbooks/API-CHANGELOG.md
# (crux#251). Until this gate existed that promise was review-enforced
# only. It works like this:
#
#   - the exported surface of each mechanism is rendered with `go doc -all`
#     into a throwaway module. The mechanism packages are standard-library
#     only (check-mechanism-deps.sh enforces that), so their files parse
#     and render on their own, offline; sandbox/profile.go is copied by
#     itself, which scopes that surface to the one file exactly as the
#     dependency gate scopes it;
#   - the surface is extracted twice — at the last tagged release
#     (API_TAG) and in the working tree — with doc comments, comment
#     lines and section headers stripped, so a comment-only edit does not
#     trip the gate, and whitespace collapsed, so go doc's column
#     alignment (which shifts when a sibling name grows) does not either;
#   - a line present at the tag but missing from the tree is a removal or
#     an in-place change: it fails the gate unless it is recorded in an
#     accepted section of the changelog;
#   - a line the tree adds over the tag is an addition: it likewise needs
#     a changelog entry.
#
# The comparison base is the tag, not the pull request's merge base,
# because that is what the promise says: reverting an addition that never
# shipped is not a breaking change, and an addition recorded when it
# landed needs no second entry while its release is pending.
#
# An entry counts as a record when one line of an accepted section —
# "## Unreleased", or the section of a release newer than API_TAG (entries
# move there when a pending release is cut, so the rename is safe in
# either order around the tag push) — carries both the surface name and
# the declaration text, in backticks, for example:
#
#   - `gate`: `func New(hooks ...Hook) *Pipeline`
#
# The scoped surface, the changelog and the tag are overridable
# (MECH_PKGS, MECH_FILES, CHANGELOG, API_TAG) so the self-test can run
# the gate against a synthetic repository.
#
# Usage: .github/scripts/check-mechanism-api.sh   (from the module root)
#   Exit 0 = pass, 1 = API change not recorded or a released line lost,
#   2 = usage error.
set -euo pipefail

MECH_PKGS="${MECH_PKGS:-effectledger audit gate}"
MECH_FILES="${MECH_FILES:-sandbox/profile.go}"
CHANGELOG="${CHANGELOG:-runbooks/API-CHANGELOG.md}"
API_TAG="${API_TAG:-}"

die() { echo "::error::$*" >&2; exit 2; }

[ -f go.mod ] || die "run from the module root (go.mod not found)"
[ -f "$CHANGELOG" ] || die "changelog $CHANGELOG not found"
command -v go >/dev/null 2>&1 || die "go is not on PATH"
command -v git >/dev/null 2>&1 || die "git is not on PATH"

# The last release the working tree is measured against.
if [ -z "$API_TAG" ]; then
  API_TAG="$(git describe --tags --match 'v*' --abbrev=0 2>/dev/null)" \
    || die "no v* tag is reachable from HEAD; set API_TAG to the release to compare against"
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/mechanism-api-check.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT
MOD="$TMP/mod"

# version_gt <a> <b> — true when version a sorts after version b. sort -V
# also orders v0.6.0-rc1 before v0.6.0, which is the order wanted here.
version_gt() {
  local top
  top="$(printf '%s\n%s\n' "$1" "$2" | LC_ALL=C sort -V | tail -n 1)"
  [ "$1" = "$top" ] && [ "$1" != "$2" ]
}

# accepted_headings — changelog sections whose entries count as a record:
# Unreleased, and any release section newer than API_TAG.
accepted_headings() {
  local h
  sed -n 's/^##[[:space:]]\{1,\}\([^[:space:]]\{1,\}\).*$/\1/p' "$CHANGELOG" |
    while IFS= read -r h; do
      case "$h" in
        Unreleased) printf '%s\n' "$h" ;;
        v[0-9]*)
          if version_gt "$h" "$API_TAG"; then printf '%s\n' "$h"; fi
          ;;
      esac
    done
}

# The accepted record, as one blob of text.
RECORD="$(awk -v heads="$(accepted_headings)" '
  BEGIN { n = split(heads, hh, "\n"); for (i = 1; i <= n; i++) want[hh[i]] = 1 }
  /^##[[:space:]]/ { cur = $2; next }
  cur in want { print }
' "$CHANGELOG")"

# recorded <label> <decl>: some accepted section has one line carrying
# both the surface label and the declaration text, each exactly, in
# backticks. The backticks are part of the match, so `A int64` does not
# record `A int` and `mech2` does not record `mech`.
recorded() {
  [ -n "$RECORD" ] && printf '%s\n' "$RECORD" | grep -F -- "\`$2\`" | grep -F -- "\`$1\`" >/dev/null
}

# build_module <tree|rev> [rev] — assemble the throwaway module with one
# directory per surface. The go directive is copied from the compared
# tree's go.mod; GOTOOLCHAIN=local in the go doc call then keeps the
# whole extraction offline.
build_module() {
  local mode="$1" rev="${2:-}" gover surface dir f
  rm -rf "$MOD"
  mkdir -p "$MOD"
  if [ "$mode" = tree ]; then
    gover="$(awk '$1 == "go" { print $2; exit }' go.mod)"
  else
    gover="$(git show "$rev:go.mod" 2>/dev/null | awk '$1 == "go" { print $2; exit }')"
  fi
  : "${gover:=1.21}"
  {
    echo "module tmpmechapi"
    echo "go ${gover}"
  } >"$MOD/go.mod"
  for surface in $MECH_PKGS; do
    dir="$MOD/$surface"
    mkdir -p "$dir"
    if [ "$mode" = tree ]; then
      while IFS= read -r f; do cp "$f" "$dir/"; done \
        < <(find "$surface" -maxdepth 1 -type f -name '*.go' ! -name '*_test.go' 2>/dev/null | LC_ALL=C sort)
    else
      while IFS= read -r f; do
        git show "$rev:$f" >"$dir/$(basename "$f")"
      done < <(git ls-tree -r --name-only "$rev" -- "$surface" | awk -F/ 'NF == 2 && /\.go$/ && $0 !~ /_test\.go$/')
    fi
  done
  for surface in $MECH_FILES; do
    dir="$MOD/$(dirname "$surface")"
    mkdir -p "$dir"
    if [ "$mode" = tree ]; then
      [ -f "$surface" ] || continue
      cp "$surface" "$dir/"
    elif git cat-file -e "$rev:$surface" 2>/dev/null; then
      git show "$rev:$surface" >"$dir/$(basename "$surface")"
    fi
  done
}

# surface_lines <label> <docdir> — the label's surface as go doc renders
# it, one "<label>\t<declaration>" line per exported API line. A surface
# with no Go files (a package that did not exist at the tag, or a deleted
# mechanism file) renders as nothing, which is what the comparison needs.
surface_lines() {
  local label="$1" docdir="$2" out
  ls "$MOD/$docdir"/*.go >/dev/null 2>&1 || return 0
  out="$(cd "$MOD" && GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOFLAGS='' \
    go doc -all "./$docdir" 2>"$TMP/godoc.err")" || {
    echo "::error::go doc failed on the $label surface (at $API_TAG or in the working tree):" >&2
    sed 's/^/  /' "$TMP/godoc.err" >&2
    exit 2
  }
  printf '%s\n' "$out" | awk -v l="$label" '
    /^[[:space:]]*$/ { next }             # blank
    /^[[:space:]]*\/\// { next }          # comment lines
    /^ / { next }                         # doc prose (space-indented)
    /^package / { inpkg = 1; next }       # package header; the package
    /^[A-Z]+$/ { inpkg = 0; next }        # doc follows unindented, up to
    inpkg { next }                        # the first section header
    {
      i = index($0, "//")                 # trailing comment, but only
      if (i > 0) {                        # when no string literal opens
        pre = substr($0, 1, i - 1)        # before it: a // inside a
        if (pre !~ /"/ && pre !~ /`/) $0 = pre   # quoted value is content
      }
      gsub(/^[[:space:]]+/, "")
      gsub(/[[:space:]]+$/, "")
      gsub(/[[:space:]]+/, " ")
      if ($0 != "") print l "\t" $0
    }
  '
}

# extract_into <file> <tree|rev> [rev] — every surface, labeled and sorted.
extract_into() {
  local dest="$1" mode="$2" rev="${3:-}" surface
  : >"$dest"
  build_module "$mode" "$rev"
  for surface in $MECH_PKGS; do
    surface_lines "$surface" "$surface" >>"$dest" || exit 2
  done
  for surface in $MECH_FILES; do
    surface_lines "$surface" "$(dirname "$surface")" >>"$dest" || exit 2
  done
  LC_ALL=C sort -o "$dest" "$dest"
}

extract_into "$TMP/old" rev "$API_TAG"
extract_into "$TMP/new" tree

removed="$(LC_ALL=C comm -23 "$TMP/old" "$TMP/new")"
added="$(LC_ALL=C comm -13 "$TMP/old" "$TMP/new")"
added_n="$(grep -c . <<<"$added" || true)"
removed_n="$(grep -c . <<<"$removed" || true)"

status=0

if ! grep -qE '^##[[:space:]]+Unreleased' "$CHANGELOG"; then
  echo "::error::$CHANGELOG has no \"## Unreleased\" section; every mechanism API change since $API_TAG is recorded there" >&2
  status=1
fi

if [ -n "$removed" ]; then
  while IFS=$'\t' read -r label decl; do
    [ -n "$label" ] || continue
    if recorded "$label" "$decl"; then
      echo "::warning::$label: recorded breaking change since $API_TAG: $decl" >&2
    else
      echo "::error::$label: released API line removed or changed since $API_TAG:" >&2
      echo "  $decl" >&2
      echo "  The additive-only contract (CONTRIBUTING.md, \"The mechanism contract\") allows removal or in-place change only in a major release. Restore the line, or record the breaking change under \"## Unreleased\" in $CHANGELOG, with the maintainer decision that approved it, as:" >&2
      echo "  - \`${label}\` (breaking): \`${decl}\`" >&2
      status=1
    fi
  done <<<"$removed"
fi

if [ -n "$added" ]; then
  while IFS=$'\t' read -r label decl; do
    [ -n "$label" ] || continue
    if recorded "$label" "$decl"; then
      :
    else
      echo "::error::$label: API addition since $API_TAG is not recorded in $CHANGELOG:" >&2
      echo "  $decl" >&2
      echo "  Add a line under \"## Unreleased\" naming $label and carrying the declaration in backticks, for example:" >&2
      echo "  - \`${label}\`: \`${decl}\`" >&2
      status=1
    fi
  done <<<"$added"
fi

if [ "$status" -eq 0 ]; then
  echo "mechanism api: ok (${MECH_PKGS}; ${MECH_FILES}) against ${API_TAG} (+${added_n} -${removed_n}, all recorded)"
fi
exit "$status"
