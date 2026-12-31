#!/usr/bin/env bash
# v6-drift-report.sh — the content-level drift report between this
# repository and Hive v6's in-tree src/crux copy (crux#459, option B).
#
# WHY: since #192 removed the last crux-side guard, nothing compares the
# two trees content-wise. The v7 sync reacts only to missing symbols, so a
# port that silently reverts decided behaviour stays green — #357 (the
# #354 port undid #208's 20000-row tmux history default and removed the
# tests that pinned it) was found by a person reading code. This script
# rebuilds that guard as a report: every path where the trees disagree is
# a row, and a row that later converges while the v6 side stood still is
# the silent-revert signature.
#
# The v6 side is compared through the same mechanical rewrites the v7 sync
# applies to its ports (hive v6's v7-sync-stale-pin.sh, rewrite_patch):
# path rewrite src/crux/<path> -> <path> (src/crux/README.md ->
# docs/MODULE.md) and module-path rewrite
# github.com/hivecommons/hive/crux -> github.com/hivecommons/crux.
# The module-path rewrite normalizes BOTH trees, not just v6's copy: this
# repository itself still embeds the old path in places (the
# sandbox/substrateapi .proto go_package options and generated .pb.go
# descriptors are byte-identical to v6's), so a one-sided rewrite would
# manufacture drift the trees do not have. Convergence is judged after
# those rewrites, so a file that differs only by import path is not
# drift — in either direction.
#
# Each divergent path is a row with a direction, from the last commit that
# touched the path on each side:
#   v6-ahead   — v6's copy changed later than this repository's file: an
#                un-ported v6 change (port it or track it; CONTRIBUTING.md
#                "Ports from Hive v6").
#   crux-ahead — this repository changed later: expected, crux is the
#                source of truth and v6's copy is stale.
#   v6-only    — the path exists only in v6's copy: un-ported v6 content.
#   unknown    — neither side's last-touch commit could be read.
# Paths only on the crux side are counted, not rowed: new files here are
# the normal direction of development.
#
# --since PREV (the previous report, e.g. the body of the drift issue)
# adds the run-to-run verdicts:
#   - a crux-ahead row whose path now converges while its v6 commit is
#     unchanged is a possible silent revert (the #357 class): a change
#     made here was replaced by v6's older copy without v6 moving. This is
#     the only red condition (exit 1). A deliberate hand port that takes
#     v6's side of a file can trip it; the row asks for a look, not for a
#     revert.
#   - rows that converged any other way (v6 caught up with a back-port,
#     or a port adopted v6's side of a v6-ahead row) are listed as
#     resolved, not red.
#
# Usage: .github/scripts/v6-drift-report.sh [--since PREV] <crux-repo> <hive-repo> [<hive-ref>]
#   <crux-repo>  a git checkout of this repository; its HEAD is compared.
#   <hive-repo>  a git checkout of hivecommons/hive with <hive-ref> present.
#   <hive-ref>   the v6 ref to compare against (default HEAD).
#   Run from anywhere. Exit 0 = report written (divergence alone is not an
#   error); 1 = possible silent reverts (the report is still written);
#   2 = usage or environment error. The markdown report goes to stdout.
set -euo pipefail

OLD_MODULE='github.com/hivecommons/hive/crux'
NEW_MODULE='github.com/hivecommons/crux'
V6_DIR='src/crux'
# How much of a sha the report shows and the --since comparison reads.
SHORT_SHA=12

die() { echo "v6-drift-report: $*" >&2; exit 2; }

PREV=''
while [ "$#" -gt 0 ]; do
  case "$1" in
    --since)
      [ "$#" -ge 2 ] || die "--since needs a file argument"
      PREV="$2"
      shift 2
      ;;
    -*) die "unknown option: $1" ;;
    *) break ;;
  esac
done
[ "$#" -ge 2 ] && [ "$#" -le 3 ] || die "usage: v6-drift-report.sh [--since PREV] <crux-repo> <hive-repo> [<hive-ref>]"
CRUX="$1"
HIVE="$2"
REF="${3:-HEAD}"

[ -d "$CRUX/.git" ] || die "not a git checkout: $CRUX"
[ -d "$HIVE/.git" ] || die "not a git checkout: $HIVE"
git -C "$CRUX" rev-parse --verify -q HEAD >/dev/null || die "no HEAD in $CRUX"
git -C "$HIVE" rev-parse --verify -q "$REF" >/dev/null || die "no ref $REF in $HIVE"
if [ -n "$PREV" ] && [ ! -f "$PREV" ]; then
  # A first run has no previous report; a renamed or deleted file is not
  # one either. Tolerate it rather than failing the whole report.
  echo "v6-drift-report: no previous report at $PREV; treating this as a first run" >&2
  PREV=''
fi

CRUX_SHA="$(git -C "$CRUX" rev-parse HEAD)"
HIVE_SHA="$(git -C "$HIVE" rev-parse "$REF")"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/v6-drift-report.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

# --- materialize both trees from git, not the working tree ----------------
#
# git archive of the ref, so a dirty checkout never reads as drift and the
# compared content is exactly the committed one.

mkdir -p "$WORK/crux" "$WORK/v6"
git -C "$CRUX" archive --format=tar HEAD | tar -x -C "$WORK/crux" \
  || die "cannot archive HEAD of $CRUX"
git -C "$HIVE" archive --format=tar "$REF" -- "$V6_DIR" | tar -x -C "$WORK/v6" \
  || die "cannot archive $V6_DIR at $HIVE_SHA in $HIVE"
[ -d "$WORK/v6/$V6_DIR" ] || die "no $V6_DIR at $HIVE_SHA in $HIVE"

# Path rewrite: src/crux/<path> -> <path>, src/crux/README.md ->
# docs/MODULE.md, exactly as the sync's rewrite_patch maps ports.
rewrite_v6_path() {
  local rel="${1#"$V6_DIR"/}"
  if [ "$rel" = 'README.md' ]; then
    printf '%s\n' 'docs/MODULE.md'
  else
    printf '%s\n' "$rel"
  fi
}

# Collect the file list before moving anything: rewriting the tree while
# find walks it is a race.
find "$WORK/v6/$V6_DIR" -type f >"$WORK/v6-files.txt"
while IFS= read -r f; do
  rel="${f#"$WORK/v6/$V6_DIR"/}"
  dest="$WORK/v6root/$(rewrite_v6_path "$rel")"
  mkdir -p "$(dirname "$dest")"
  mv "$f" "$dest"
done <"$WORK/v6-files.txt"
rm -rf "$WORK/v6"

# Module-path rewrite, the second half of rewrite_patch — applied to BOTH
# trees. This repository is the rewrite's destination so its files usually
# carry the new path already, but not everywhere: sandbox/substrateapi
# still embeds the old one and is byte-identical to v6's copy, so
# rewriting only the v6 side would row those files forever and seed a
# false silent-revert alarm the day one of them is cleaned up to the new
# path. Normalizing both sides keeps a module-path difference from reading
# as drift in either direction. grep -l with the fixed string keeps the
# rewrite to files that mention the old path: a file importing a sibling
# package would otherwise read as drift in every line.
rewrite_module_paths() { # rewrite_module_paths <tree-root>
  while IFS= read -r f; do
    sed -i "s#${OLD_MODULE}#${NEW_MODULE}#g" "$f"
  done < <(grep -rl -F "$OLD_MODULE" "$1" || true)
}
rewrite_module_paths "$WORK/v6root"
rewrite_module_paths "$WORK/crux"

# --- last-touch maps ---------------------------------------------------------
#
# One git log pass per side, keeping the first — newest — commit seen per
# path. %ct (committer date, unix) compares; %cd (short) displays. awk
# reads the 40-hex sha by length and character class: interval expressions
# ({40}) are not portable across awk implementations.
#
# --name-only lists no paths for a merge commit, so a v6 change that lands
# through a merge is invisible to a plain walk: a path only such a commit
# touched (a v5 -> v6 forward-merge's hand resolution) has no last-touch
# at all and rows as `unknown`, and a path it changed on top of an older
# commit reads as "v6 stood still" in the --since verdicts. The v6-side
# walk therefore passes --diff-merges=first-parent, so a merge lists the
# paths it changed against its first parent. This repository's own history
# is squash-merged (no merge commits), so the crux-side walk needs nothing.
# The sync's commit window stays --no-merges (it ports commits, not
# contents), which is why this report is the only guard that rows a
# merge-delivered v6 change at all.

touch_map() { # touch_map <repo> <ref> [<pathspec>...] > map.tsv
  local repo="$1" ref="$2"
  shift 2
  git -C "$repo" log --format='%H%x09%ct%x09%cd' --date=short --name-only "$ref" "$@" |
    awk -F'\t' '
      NF == 3 && length($1) == 40 && $1 !~ /[^0-9a-f]/ { sha = $1; ts = $2; day = $3; next }
      NF == 1 && $1 != "" { if (!($1 in seen)) { seen[$1] = 1; print $1 "\t" sha "\t" ts "\t" day } }
    '
}

declare -A C_SHA C_TS C_DAY V_SHA V_TS V_DAY
while IFS=$'\t' read -r path sha ts day; do
  C_SHA["$path"]="$sha" C_TS["$path"]="$ts" C_DAY["$path"]="$day"
done < <(touch_map "$CRUX" HEAD)
while IFS=$'\t' read -r path sha ts day; do
  mapped="$(rewrite_v6_path "$path")"
  V_SHA["$mapped"]="$sha" V_TS["$mapped"]="$ts" V_DAY["$mapped"]="$day"
done < <(touch_map "$HIVE" "$REF" --diff-merges=first-parent -- "$V6_DIR")

# --- the previous report's rows, if any --------------------------------------
#
# Rows are `| \`path\` | direction | crux cell | v6 cell |`; the v6 cell
# starts with the 12-hex sha inside backticks. Unparsable lines (a hand
# edit, prose) are ignored rather than guessed at.

declare -A P_DIR P_V6SHA
if [ -n "$PREV" ]; then
  while IFS='|' read -r _ path direction _ v6cell _; do
    path="${path// /}"
    path="${path#\`}"
    path="${path%\`}"
    direction="${direction// /}"
    v6cell="${v6cell// /}"
    v6cell="${v6cell#\`}"
    v6cell="${v6cell%%\`*}"
    case "$direction" in
      v6-ahead | crux-ahead | v6-only | unknown) ;;
      *) continue ;;
    esac
    case "$v6cell" in
      *[!0-9a-f]* | '') continue ;;
    esac
    P_DIR["$path"]="$direction"
    P_V6SHA["$path"]="$v6cell"
  done <"$PREV"
fi

# --- compare -------------------------------------------------------------------

# cell_for SHA DAY — a last-change table cell: the short sha in backticks
# and the day. The --since comparison reads the same short sha back, so
# the report and the verdicts cannot disagree on length.
cell_for() {
  local sha="${1:-}"
  sha="${sha:0:$SHORT_SHA}"
  printf '`%s` %s' "$sha" "${2:-}"
}

list_paths() { find . -type f | sed 's|^\./||'; }
{
  (cd "$WORK/crux" && list_paths)
  (cd "$WORK/v6root" && list_paths)
} | LC_ALL=C sort -u >"$WORK/paths.txt"

converged=0
crux_only=0
rows_v6ahead=0
rows_cruxahead=0
rows_v6only=0
rows_unknown=0
declare -A ROWED # every path with a row this run, for the --since verdicts
: >"$WORK/rows.tsv" # path <TAB> direction <TAB> crux cell <TAB> v6 cell

while IFS= read -r path; do
  if [ -f "$WORK/crux/$path" ]; then in_crux=1; else in_crux=0; fi
  if [ -f "$WORK/v6root/$path" ]; then in_v6=1; else in_v6=0; fi
  if [ "$in_crux" = 1 ] && [ "$in_v6" = 1 ]; then
    if cmp -s "$WORK/crux/$path" "$WORK/v6root/$path"; then
      converged=$((converged + 1))
      continue
    fi
  fi
  # Cells never hold an empty string: `read` with a tab IFS collapses the
  # empty field a v6-only row would put between two tabs, which shifts
  # every later cell. A dash placeholder keeps the columns aligned.
  crux_cell='-'
  v6_cell="$(cell_for "${V_SHA["$path"]:-}" "${V_DAY["$path"]:-}")"
  if [ "$in_crux" = 0 ] && [ "$in_v6" = 1 ]; then
    direction='v6-only'
    rows_v6only=$((rows_v6only + 1))
  elif [ "$in_crux" = 1 ] && [ "$in_v6" = 0 ]; then
    # New files here are the normal direction of development: counted,
    # not rowed.
    crux_only=$((crux_only + 1))
    continue
  else
    c_ts="${C_TS["$path"]:-0}"
    v_ts="${V_TS["$path"]:-0}"
    if [ "$c_ts" = 0 ] || [ "$v_ts" = 0 ]; then
      direction='unknown'
      rows_unknown=$((rows_unknown + 1))
    elif [ "$v_ts" -gt "$c_ts" ]; then
      direction='v6-ahead'
      rows_v6ahead=$((rows_v6ahead + 1))
    else
      direction='crux-ahead'
      rows_cruxahead=$((rows_cruxahead + 1))
    fi
    crux_cell="$(cell_for "${C_SHA["$path"]:-}" "${C_DAY["$path"]:-}")"
  fi
  ROWED["$path"]=1
  printf '%s\t%s\t%s\t%s\n' "$path" "$direction" "$crux_cell" "$v6_cell" >>"$WORK/rows.tsv"
done <"$WORK/paths.txt"

# --- run-to-run verdicts ---------------------------------------------------------

alarms=0
new_rows=0
: >"$WORK/alarms.md"
: >"$WORK/resolved.md"
: >"$WORK/new.tsv"

while IFS=$'\t' read -r path direction crux_cell v6_cell; do
  if [ -n "${P_DIR["$path"]:-}" ]; then
    continue
  fi
  new_rows=$((new_rows + 1))
  printf '%s\t%s\t%s\t%s\n' "$path" "$direction" "$crux_cell" "$v6_cell" >>"$WORK/new.tsv"
done <"$WORK/rows.tsv"

# ${#P_DIR[@]} on a declared-but-empty array is an unbound-variable error
# under set -u (bash 5.2 still), so the emptiness test uses the ${arr[*]+x}
# guard instead.
if [ "${P_DIR[*]+x}" = x ]; then
  for path in "${!P_DIR[@]}"; do
    if [ -n "${ROWED["$path"]:-}" ]; then
      continue # still divergent: its row carries the current verdict
    fi
    v6_sha="${V_SHA["$path"]:-}"
    v6_sha="${v6_sha:0:$SHORT_SHA}"
    if [ -z "$v6_sha" ]; then
      # An unreadable v6 last-touch must not silently read as "v6 moved"
      # and mask an alarm: name the path for a hand judgement instead.
      printf -- '- `%s` left the rows but its v6 last-touch is unreadable; judge the convergence by hand.\n' \
        "$path" >>"$WORK/resolved.md"
      continue
    fi
    if [ "$v6_sha" != "${P_V6SHA["$path"]:-}" ]; then
      printf -- '- `%s` left the rows: v6 moved (`%s`), so this repository did not adopt a stale copy.\n' \
        "$path" "$v6_sha" >>"$WORK/resolved.md"
      continue
    fi
    if [ "${P_DIR["$path"]}" = 'crux-ahead' ]; then
      alarms=$((alarms + 1))
      printf -- '- `%s` was crux-ahead and now matches v6 exactly while v6 stood still (`%s`): a change made here may have been replaced by the older v6 copy — check for a silent revert (the #357 class).\n' \
        "$path" "$v6_sha" >>"$WORK/alarms.md"
    else
      printf -- '- `%s` left the rows: v6 stood still (`%s`), so a port adopted v6 side.\n' \
        "$path" "$v6_sha" >>"$WORK/resolved.md"
    fi
  done
fi

# --- the report --------------------------------------------------------------------

total_rows=$((rows_v6ahead + rows_cruxahead + rows_v6only + rows_unknown))

cat <<EOF
<!-- v6-drift-report -->
# v6 src/crux drift

Generated $(date -u +%Y-%m-%dT%H:%M:%SZ) from crux \`${CRUX_SHA:0:$SHORT_SHA}\` against hive \`${HIVE_SHA:0:$SHORT_SHA}\` ($V6_DIR at $REF, path- and module-rewritten as the v7 sync ports it).

**$total_rows divergent paths** — $rows_v6ahead v6-ahead (un-ported v6 change), $rows_cruxahead crux-ahead (decided here; v6's copy is stale), $rows_v6only v6-only, $rows_unknown unknown. $converged converged, $crux_only crux-only (counted, not rowed: this repository is the source of truth).

EOF

if [ -s "$WORK/alarms.md" ]; then
  cat <<'EOF'
## Possible silent reverts

A path that was crux-ahead, now matches v6 exactly, while v6's last change to it did not move. That is the shape of a port quietly replacing a change made here (#357). Check each before closing:

EOF
  cat "$WORK/alarms.md"
  printf '\n'
fi

if [ "$new_rows" -gt 0 ]; then
  printf '## New since the last report (%s)\n\n| path | direction | last crux change | last v6 change |\n|---|---|---|---|\n' "$new_rows"
  while IFS=$'\t' read -r path direction crux_cell v6_cell; do
    printf '| `%s` | %s | %s | %s |\n' "$path" "$direction" "$crux_cell" "$v6_cell"
  done <"$WORK/new.tsv"
  printf '\n'
fi

if [ -s "$WORK/resolved.md" ]; then
  printf '## Resolved since the last report\n\n'
  cat "$WORK/resolved.md"
  printf '\n'
fi

printf '## Divergent paths\n\n| path | direction | last crux change | last v6 change |\n|---|---|---|---|\n'
while IFS=$'\t' read -r path direction crux_cell v6_cell; do
  printf '| `%s` | %s | %s | %s |\n' "$path" "$direction" "$crux_cell" "$v6_cell"
done <"$WORK/rows.tsv"

if [ "$total_rows" -eq 0 ]; then
  printf '_No divergent paths: every comparable path converges after the port rewrites._\n'
fi

printf '\nRows are the tracked record (#459 option B): port a v6-ahead row or track it (CONTRIBUTING.md, "Ports from Hive v6"); a crux-ahead row needs nothing. A crux-ahead row that later converges while its v6 commit stands still is reported above as a possible silent revert.\n'

if [ "$alarms" -gt 0 ]; then
  exit 1
fi
exit 0
