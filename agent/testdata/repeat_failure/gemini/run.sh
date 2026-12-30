#!/usr/bin/env bash
# Repeat-failure harness for gemini (hivecommons/crux#516).
#
# Runs the real Gemini CLI headless (`gemini -p`, the headless form of the
# `gemini --model <model>` TUI Hive launches in a tmux pane: the model flag is
# the one backendLaunchCmd renders; `-p`, the unattended approval posture `-y`
# and `--skip-trust` (the throwaway cwd is not a trusted workspace) are the
# harness's additions — in the TUI the human in the pane answers the approval)
# against a stub model provider (../stub_provider.py, native Gemini
# generateContent format) that asks for one `run_shell_command` call,
# `ls /nonexistent`. The stub rides GOOGLE_GEMINI_BASE_URL with a throwaway
# GEMINI_API_KEY (a settings.json in the throwaway HOME selects the
# gemini-api-key auth type), so no login or API key of yours is read and the
# only model endpoint is the stub. gemini runs each `run_shell_command` as
# `bash -c` inside its own status wrapper (`( trap … EXIT; <cmd> );
# __code=$?; exit $__code`), resolving a bash itself (the environment carries
# no SHELL), so the route does not depend on the SHELL crux exports.
# bash_env.sh is the script exactly as Hive renders it
# (TestRepeatFailureGeminiBashEnvGolden); this script only fills in the record
# path. Writes `gemini --version` and the records the run produced to
# evidence.txt, which TestRepeatFailureGeminiHarnessEvidence checks.
#
# Needs gemini, python3 and bash 4 or newer. Runs with a cleared environment
# in a throwaway HOME under $TMPDIR (usage statistics and telemetry switched
# off in the settings and through GEMINI_TELEMETRY_ENABLED), so no login or
# API key of yours is read and the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-gemini.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=run_shell_command timeout 200 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

mkdir -p "$work/home/.gemini" "$work/cwd"
sed "s|__RF_RECORD_PATH__|$work/records.jsonl|" "$here/bash_env.sh" > "$work/bash_env.sh"
cat > "$work/home/.gemini/settings.json" <<JSON
{"security":{"auth":{"selectedType":"gemini-api-key"}},"privacy":{"usageStatisticsEnabled":false}}
JSON

version=$(env -i PATH="$PATH" HOME="$work/home" gemini --version)
# SHLVL=1 as in Hive, which starts gemini from a tmux pane shell.
(cd "$work/cwd" && env -i PATH="$PATH" HOME="$work/home" \
  TMPDIR="$work" SHLVL=1 BASH_ENV="$work/bash_env.sh" \
  GEMINI_API_KEY=stub GOOGLE_GEMINI_BASE_URL="http://127.0.0.1:$port" \
  GEMINI_TELEMETRY_ENABLED=false \
  timeout 150 gemini --model rf-stub -y --skip-trust -p "run the command" \
  </dev/null >/dev/null)
if [ ! -s "$work/records.jsonl" ]; then
  echo "run.sh: the gemini run wrote no record" >&2
  exit 1
fi

{
  echo "# gemini --version"
  echo "$version"
  echo "# stub provider: one run_shell_command call, ls /nonexistent"
  echo "# records.jsonl written by Hive's BASH_ENV route: gemini -p"
  cat "$work/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
