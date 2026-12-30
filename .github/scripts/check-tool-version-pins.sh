#!/usr/bin/env bash
# check-tool-version-pins.sh — assert the tools that installer actions
# download are pinned to an exact version in this repository, not a floating
# range or the action's own default.
#
# WHY (crux#571): release.yml built and signed every published artifact with
# goreleaser and cosign whose versions nothing in this repository chose:
# `version: "~> v2"` resolved the newest goreleaser v2 at the moment a tag
# was cut, and cosign-installer without a `cosign-release` input installs
# whatever the action's own (SHA-pinned) commit bakes in as its default, so
# a routine Dependabot bump of the action silently moved the signer.
# check-action-pins.sh already enforces that every `uses:` is a 40-hex SHA,
# but the pin covers the action, not the tool it downloads — and that script
# is a verbatim copy of hive's src/scripts/check-action-pins.sh that must
# not be forked, so this companion gate carries the version-input half.
#
# The check is shape-only and needs no network; a fabricated-but-well-formed
# vX.Y.Z is caught by the goreleaser-check job, which downloads the pinned
# version on every PR. It covers the two installer actions this repository
# uses, in the step form GitHub's own examples (and every workflow here)
# write: the `with:` inputs follow the `uses:` key of the same step. Add a
# row to the action table in the awk program when a workflow starts using
# another action whose tool version floats without an explicit input.
#
# Usage: .github/scripts/check-tool-version-pins.sh [workflow-dir]
set -uo pipefail

DIR="${1:-.github/workflows}"
[ -d "$DIR" ] || { echo "::error::workflow directory $DIR not found" >&2; exit 2; }

status=0
# One awk pass per file, so a step half-read at the end of one workflow
# cannot leak into the next (same reason check-test-skips.sh runs one awk
# pass per log).
while IFS= read -r f; do
  awk -v file="$f" '
    BEGIN { bad = 0; watching = 0; step_indent = -1 }
    # Report the step being watched, if its input never pinned the tool.
    function flush() {
      if (watching) {
        if (!found)
          printf "::error file=%s,line=%d::FLOATING-TOOL %s has no %s input, so the action — not this repository — chooses the tool version. Pin it: %s: vX.Y.Z\n", file, uses_line, action, key, key
        else
          # value, not raw: raw still carries the YAML quotes, and the
          # format adds its own, so raw would print them twice.
          printf "::error file=%s,line=%d::FLOATING-TOOL %s %s is \"%s\", not an exact vX.Y.Z pin, so the tool version floats\n", file, uses_line, action, key, value
        bad = 1
      }
      watching = 0
    }
    {
      line = $0
      # Blank and comment-only lines belong to no step and end none.
      if (line ~ /^[ \t]*$/ || line ~ /^[ \t]*#/) next
      match(line, /^[ \t]*/)
      indent = RLENGTH
      item = (line ~ /^[ \t]*-/)
      # The watched step ends at the next list item at or above its own
      # indent, or at any key above it (the job resumes). Deeper lines —
      # `with:` blocks, nested lists — stay inside it. step_indent is the
      # dash indent of the enclosing step, so it is only updated while no
      # step is being watched: a list nested inside a `with:` input must
      # not become the boundary.
      if (watching && ((item && indent <= step_indent) || (!item && indent < step_indent))) flush()
      if (item && !watching) step_indent = indent
      if (line ~ /^[ \t]*(-[ \t]+)?uses:[ \t]*goreleaser\/goreleaser-action@/) {
        flush()
        action = "goreleaser/goreleaser-action"; key = "version"
        uses_line = FNR; found = 0; raw = ""
        watching = 1
        next
      }
      if (line ~ /^[ \t]*(-[ \t]+)?uses:[ \t]*sigstore\/cosign-installer@/) {
        flush()
        action = "sigstore/cosign-installer"; key = "cosign-release"
        uses_line = FNR; found = 0; raw = ""
        watching = 1
        next
      }
      if (watching && line ~ ("^[ \t]+" key ":")) {
        found = 1
        raw = line
        sub("^[ \t]*" key ":[ \t]*", "", raw)
        # A quoted value keeps everything up to its closing quote (a range
        # like "~> v2" contains spaces); a bare one ends at the first
        # whitespace, which drops an inline comment.
        value = raw
        q = substr(value, 1, 1)
        if (q == "\"" || q == "\047") {
          rest = substr(value, 2)
          closing = index(rest, q)
          value = (closing > 0) ? substr(rest, 1, closing - 1) : rest
        } else {
          sub(/[ \t].*$/, "", value)
        }
        if (value ~ /^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$/) watching = 0
      }
    }
    END { flush(); exit bad }
  ' "$f" || status=1
done < <(find "$DIR" -type f \( -name '*.yml' -o -name '*.yaml' \) | LC_ALL=C sort)

if [ "$status" -ne 0 ]; then
  echo "tool version pin check FAILED"
  exit 1
fi
echo "tool version pin check OK"
