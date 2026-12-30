#!/usr/bin/env bash
# Repeat-failure harness for opencode (hivecommons/crux#516).
#
# Runs the real OpenCode CLI headless (`opencode run`) against a stub model
# provider (../stub_provider.py, OpenAI chat-completions format) that asks for
# one `shell` call, `ls /nonexistent`, with BASH_ENV and SHELL set the way
# Hive sets them and the standalone/auto flags opencodeLaunchCmd renders.
# SHELL=/bin/bash matters here as nowhere else: opencode runs each command in
# `$SHELL -c`, and only a bash shell reads BASH_ENV (the pod's default dash
# would leave the route silent). The model rides in OPENCODE_CONFIG_CONTENT,
# as agentEnvPairs sends it for the TUI (which has no --model flag), here
# extended with the stub provider. bash_env.sh is the script exactly as Hive
# renders it (TestRepeatFailureOpencodeBashEnvGolden); this script only fills
# in the record path. Writes `opencode --version` and the records the run
# produced to evidence.txt, which TestRepeatFailureOpencodeHarnessEvidence
# checks.
#
# Needs opencode, python3 and bash 4 or newer. Runs with a cleared environment
# in a throwaway HOME (and XDG tree) under $TMPDIR, so no login or API key of
# yours is read and the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-opencode.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=shell timeout 200 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

mkdir -p "$work/home" "$work/cwd"
sed "s|__RF_RECORD_PATH__|$work/records.jsonl|" "$here/bash_env.sh" > "$work/bash_env.sh"
cat > "$work/config.json" <<JSON
{"model":"rfstub/rf-stub","provider":{"rfstub":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://127.0.0.1:$port/v1","apiKey":"{env:RF_STUB_KEY}"},"models":{"rf-stub":{}}}}}
JSON

version=$(env -i PATH="$PATH" HOME="$work/home" opencode --version)
# SHLVL=1 as in Hive, which starts opencode from a tmux pane shell.
(cd "$work/cwd" && env -i PATH="$PATH" HOME="$work/home" \
  XDG_CONFIG_HOME="$work/home/.config" XDG_DATA_HOME="$work/home/.local/share" \
  XDG_STATE_HOME="$work/home/.local/state" XDG_CACHE_HOME="$work/home/.cache" \
  TMPDIR="$work" SHELL=/bin/bash SHLVL=1 BASH_ENV="$work/bash_env.sh" RF_STUB_KEY=stub \
  OPENCODE_CONFIG_CONTENT="$(cat "$work/config.json")" \
  timeout 150 opencode run --standalone --auto "run the command" </dev/null >/dev/null)
if [ ! -s "$work/records.jsonl" ]; then
  echo "run.sh: the opencode run wrote no record" >&2
  exit 1
fi

{
  echo "# opencode --version"
  echo "$version"
  echo "# stub provider: one shell call, ls /nonexistent"
  echo "# records.jsonl written by Hive's BASH_ENV route: opencode run"
  cat "$work/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
