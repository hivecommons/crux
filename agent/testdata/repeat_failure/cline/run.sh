#!/usr/bin/env bash
# Repeat-failure harness for cline (#474).
#
# Runs the real Cline CLI through crux's own `cline-turn` runner, built from
# this tree, the way a Hive kick runs it: `--repeat-failure-record` names the
# record file and cline-turn appends one record per command Cline's
# `run_commands` tool ran. The stub model provider (../stub_provider.py) asks
# for one `run_commands` call, `ls /nonexistent`, then ends the turn with
# Cline's `submit_and_exit`. Writes `cline --version` and the record file to
# evidence.txt.
#
# Today the run stops before the model call: cline-turn itself refuses the
# launch. #504 (option B) decided cline-turn grants per-turn workspace trust
# only after a pre-launch canary turn verifies the CLI keeps workspace hooks
# and plugins off in a trusted run, and on cline 3.0.77 that canary sees the
# workspace's own extensions execute, so every turn is refused until a Cline
# CLI that suppresses workspace extensions is installed. With trust granted
# (tried locally, not committed) the real CLI wrote the expected record:
# `ls /nonexistent`, exit 2, route `cline_turn`. Once such a CLI is installed,
# run this, commit evidence.txt, add its evidence test and move the cline row
# to Covered.
#
# Needs go, cline and python3. Runs in a throwaway HOME with Cline's
# telemetry off (DO_NOT_TRACK=1: no harness run phones home, and a host whose
# egress stalls it does not run into cline-turn's capability-probe timeout);
# touches nothing else.
set -euo pipefail
export DO_NOT_TRACK=1
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../../.." && pwd)
work="$here/.run"
rm -rf "$work"
mkdir -p "$work/home" "$work/cwd" "$work/records" "$work/source/data/settings"
(cd "$root" && go build -o "$work/crux" ./cmd/crux)
RF_TOOL=run_commands RF_ARGS='{"commands":["ls /nonexistent"]}' \
  RF_FINISH_TOOL=submit_and_exit RF_FINISH_ARGS='{"summary":"ran the requested command","verified":true}' \
  timeout 180 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
trap 'kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")
# The provider entry as `cline auth -p openai-compatible` writes it; without
# its updatedAt, cline 3.0.77 never sends the model request.
cat > "$work/source/data/settings/providers.json" <<JSON
{"version": 1, "lastUsedProvider": "openai-compatible", "modes": {}, "providers": {"openai-compatible": {
  "settings": {"provider": "openai-compatible", "apiKey": "stub", "model": "rf-stub", "baseUrl": "http://127.0.0.1:$port/v1"},
  "updatedAt": "2026-12-29T00:00:00.000Z", "tokenSource": "manual"}}}
JSON
record="$work/records/records.jsonl"

version=$(HOME="$work/home" cline --version)
echo "run the command" > "$work/prompt.txt"
HOME="$work/home" HIVE_AGENT=rf-harness timeout 120 \
  "$work/crux" cline-turn --model openai-compatible/rf-stub --config "$work/source" \
  --prompt-file "$work/prompt.txt" \
  --cwd "$work/cwd" --state-dir "$work/state" --timeout 100s \
  --repeat-failure-record "$record" >/dev/null

{
  echo "# cline --version"
  echo "$version"
  echo "# stub provider: one run_commands call, ls /nonexistent, then submit_and_exit"
  echo "# records.jsonl written by crux cline-turn"
  cat "$record"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
