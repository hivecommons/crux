#!/usr/bin/env bash
# Repeat-failure harness for codex (hivecommons/crux#516).
#
# Runs the real Codex CLI headless (`codex exec`) against a stub model provider
# (../stub_provider.py, OpenAI Responses format) that asks for one
# `exec_command` call, `ls /nonexistent`, with BASH_ENV and SHELL set the way
# Hive sets them and the unattended flags codexUnattendedLaunchCmd renders,
# including the marker exclude (codexRepeatFailureMarkerConfig) this harness
# showed is needed. bash_env.sh is the script exactly as Hive renders it
# (TestRepeatFailureCodexBashEnvGolden); this script only fills in the record
# path. Writes `codex --version` and the records the run produced to
# evidence.txt, which TestRepeatFailureCodexHarnessEvidence checks.
#
# Needs codex, python3 and bash 4 or newer. Runs with a cleared environment in
# a throwaway HOME and CODEX_HOME under $TMPDIR, so no login or API key of
# yours is read and the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-codex.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=exec_command RF_ARGS='{"cmd":"ls /nonexistent"}' \
  timeout 200 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

mkdir -p "$work/home/.codex" "$work/cwd"
cat > "$work/home/.codex/config.toml" <<TOML
model = "rf-stub"
model_provider = "rfstub"

[model_providers.rfstub]
name = "rfstub"
base_url = "http://127.0.0.1:$port/v1"
wire_api = "responses"
env_key = "RF_STUB_KEY"
TOML
sed "s|__RF_RECORD_PATH__|$work/records.jsonl|" "$here/bash_env.sh" > "$work/bash_env.sh"

version=$(env -i PATH="$PATH" HOME="$work/home" CODEX_HOME="$work/home/.codex" codex --version)
# SHLVL=1 as in Hive, which starts codex from a tmux pane shell.
(cd "$work/cwd" && env -i PATH="$PATH" HOME="$work/home" CODEX_HOME="$work/home/.codex" \
  TMPDIR="$work" SHELL=/bin/bash SHLVL=1 BASH_ENV="$work/bash_env.sh" RF_STUB_KEY=stub \
  timeout 150 codex exec --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox \
  -c features.daemon_auto_start=false -c 'shell_environment_policy.exclude=["__HIVE_RF_PID"]' \
  "run the command" </dev/null >/dev/null)
if [ ! -s "$work/records.jsonl" ]; then
  echo "run.sh: the codex run wrote no record" >&2
  exit 1
fi

{
  echo "# codex --version"
  echo "$version"
  echo "# stub provider: one exec_command call, ls /nonexistent"
  echo "# records.jsonl written by Hive's BASH_ENV route: codex exec"
  cat "$work/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
