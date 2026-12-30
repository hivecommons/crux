#!/usr/bin/env bash
# Repeat-failure harness for pi (hivecommons/crux#516).
#
# Runs the real pi CLI headless (`pi -p`, the print mode; the model flag is
# the one piLaunchCmd renders) against a stub model provider
# (../stub_provider.py, OpenAI chat-completions format) that asks for one
# `bash` call, `ls /nonexistent`. The stub provider rides models.json in the
# throwaway HOME's ~/.pi/agent, with its own API key and baseUrl, so no login
# or API key of yours is read and the only model endpoint is the stub.
# bash_env.sh is the script exactly as crux renders it
# (TestRepeatFailurePiBashEnvGolden); this script only fills in the record
# path. Writes `pi --version` and the records the run produced to
# evidence.txt, which TestRepeatFailurePiHarnessEvidence checks.
#
# Needs pi, python3 and bash 4 or newer. Runs with a cleared environment in
# a throwaway HOME under $TMPDIR, so no login or API key of yours is read and
# the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-pi.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=bash timeout 200 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

mkdir -p "$work/home/.pi/agent" "$work/cwd"
cat > "$work/home/.pi/agent/models.json" <<JSON
{
  "providers": {
    "rfstub": {
      "name": "rfstub",
      "baseUrl": "http://127.0.0.1:$port/v1",
      "apiKey": "stub",
      "api": "openai-completions",
      "models": [
        {"id": "rf-stub", "contextWindow": 8192, "maxTokens": 1024}
      ]
    }
  }
}
JSON
sed "s|__RF_RECORD_PATH__|$work/records.jsonl|" "$here/bash_env.sh" > "$work/bash_env.sh"

version=$(env -i PATH="$PATH" HOME="$work/home" pi --version)
# SHLVL=1 as in Hive, which starts pi from a tmux pane shell. pi runs each
# bash tool call in one fresh `/bin/bash -c` (resolved from /bin/bash, not
# $SHELL), so the marker belongs to the command's shell and exactly one
# record is written.
(cd "$work/cwd" && env -i PATH="$PATH" HOME="$work/home" \
  TMPDIR="$work" SHELL=/bin/bash SHLVL=1 BASH_ENV="$work/bash_env.sh" \
  timeout 150 pi --model rfstub/rf-stub -p --no-session "run the command" </dev/null >/dev/null)
if [ ! -s "$work/records.jsonl" ]; then
  echo "run.sh: the pi run wrote no record" >&2
  exit 1
fi

{
  echo "# pi --version"
  echo "$version"
  echo "# stub provider: one bash call, ls /nonexistent"
  echo "# records.jsonl written by crux's BASH_ENV route: pi -p"
  cat "$work/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
