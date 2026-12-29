#!/usr/bin/env bash
# Repeat-failure harness for claude (hivecommons/crux#474).
#
# Runs the real Claude Code CLI headless against a stub model provider
# (../stub_provider.py, Anthropic Messages format) that asks for one `Bash`
# call, `ls /nonexistent`, with BASH_ENV and SHELL set the way Hive sets them.
# bash_env.sh is the script exactly as Hive renders it
# (TestRepeatFailureClaudeBashEnvGolden); this script only fills in the record
# path. It runs both launch shapes: `claude`, and the `--bare` shape of the
# inference backends (vllm, llm-d, litellm, watsonx). Writes `claude --version`
# and the records each run produced to evidence.txt, which
# TestRepeatFailureClaudeHarnessEvidence checks.
#
# Needs claude, python3 and bash 4 or newer. Runs with a cleared environment in
# a throwaway HOME under $TMPDIR, so no login or API key of yours is read and
# the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-claude.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=Bash RF_EXTRA_ARGS='{"description":"run the command"}' \
  timeout 400 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

# run <name> [claude flags...] runs one turn and leaves its records in
# $work/<name>/records.jsonl.
run() {
  local dir="$work/$1"
  shift
  mkdir -p "$dir/home" "$dir/cwd"
  sed "s|__RF_RECORD_PATH__|$dir/records.jsonl|" "$here/bash_env.sh" > "$dir/bash_env.sh"
  # SHLVL=1 as in Hive, which starts claude from a tmux pane shell. The CLI
  # gives its command shells a socket as stdin; with SHLVL unset, bash takes
  # that for an rshd launch, reads ~/.bashrc and skips BASH_ENV.
  (cd "$dir/cwd" && env -i PATH="$PATH" HOME="$dir/home" TMPDIR="$work" \
    SHELL=/bin/bash SHLVL=1 BASH_ENV="$dir/bash_env.sh" \
    ANTHROPIC_BASE_URL="http://127.0.0.1:$port" ANTHROPIC_API_KEY=stub \
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_TELEMETRY=1 \
    DISABLE_ERROR_REPORTING=1 DISABLE_AUTOUPDATER=1 \
    timeout 150 claude -p "run the command" --model rf-stub \
    --dangerously-skip-permissions "$@" </dev/null >/dev/null)
  if [ ! -s "$dir/records.jsonl" ]; then
    echo "run.sh: the $(basename "$dir") run wrote no record" >&2
    exit 1
  fi
}

version=$(env -i PATH="$PATH" HOME="$work" claude --version)
run claude
echo '{}' > "$work/settings.json"
run bare --bare --settings "$work/settings.json"

{
  echo "# claude --version"
  echo "$version"
  echo "# stub provider: one Bash call, ls /nonexistent"
  echo "# records.jsonl written by Hive's BASH_ENV route: claude"
  cat "$work/claude/records.jsonl"
  echo "# records.jsonl written by Hive's BASH_ENV route: claude --bare (inference backends)"
  cat "$work/bare/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
