#!/usr/bin/env bash
# Repeat-failure harness for goose (hivecommons/crux#516).
#
# Runs the real goose CLI headless (`goose run --no-session -t`, the headless
# form of the `goose run -s --text` Hive launches in a tmux pane: -s continues
# in interactive mode after the input and needs the pane's TTY, so only -s is
# dropped; the --model flag is the one backendLaunchCmd renders) against a
# stub model provider (../stub_provider.py, OpenAI chat-completions format)
# that asks for one `shell` call, `ls /nonexistent`. The stub rides the
# OPENAI_BASE_URL of goose's `openai` provider, with its own API key, so no
# login or API key of yours is read and the only model endpoint is the stub.
# goose runs each shell tool call in one fresh `/bin/bash -c` it resolves
# itself (it consults no $SHELL), so the marker belongs to the command's shell
# and exactly one record is written. bash_env.sh is the script exactly as Hive
# renders it (TestRepeatFailureGooseBashEnvGolden); this script only fills in
# the record path. Writes `goose --version` and the records the run produced
# to evidence.txt, which TestRepeatFailureGooseHarnessEvidence checks.
#
# Needs goose, python3 and bash 4 or newer. Runs with a cleared environment in
# a throwaway HOME (and XDG tree) under $TMPDIR, so no login or API key of
# yours is read and the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-goose.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=shell timeout 200 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

mkdir -p "$work/home" "$work/cwd"
sed "s|__RF_RECORD_PATH__|$work/records.jsonl|" "$here/bash_env.sh" > "$work/bash_env.sh"

version=$(env -i PATH="$PATH" HOME="$work/home" goose --version)
# SHLVL=1 as in Hive, which starts goose from a tmux pane shell. SHELL stays
# unset: goose resolves /bin/bash for its shell tool itself.
(cd "$work/cwd" && env -i PATH="$PATH" HOME="$work/home" \
  XDG_CONFIG_HOME="$work/home/.config" XDG_DATA_HOME="$work/home/.local/share" \
  XDG_STATE_HOME="$work/home/.local/state" XDG_CACHE_HOME="$work/home/.cache" \
  TMPDIR="$work" SHLVL=1 BASH_ENV="$work/bash_env.sh" \
  GOOSE_DISABLE_KEYRING=true GOOSE_PROVIDER=openai \
  OPENAI_BASE_URL="http://127.0.0.1:$port/v1" OPENAI_API_KEY=stub \
  timeout 150 goose run --no-session --model rf-stub -t "run the command" </dev/null >/dev/null)
if [ ! -s "$work/records.jsonl" ]; then
  echo "run.sh: the goose run wrote no record" >&2
  exit 1
fi

{
  echo "# goose --version"
  echo "$version"
  echo "# stub provider: one shell call, ls /nonexistent"
  echo "# records.jsonl written by Hive's BASH_ENV route: goose run"
  cat "$work/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
