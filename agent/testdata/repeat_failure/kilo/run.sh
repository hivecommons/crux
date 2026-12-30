#!/usr/bin/env bash
# Repeat-failure harness for kilo (hivecommons/crux#516).
#
# Runs the real Kilo Code CLI headless (`kilo run`, the headless form of the
# bare `kilo` TUI Hive launches in a tmux pane: backendLaunchCmd's default
# branch renders the bare binary, so there is no flag spelling to keep) against
# a stub model provider (../stub_provider.py, OpenAI chat-completions format)
# that asks for one `bash` call, `ls /nonexistent` (kilo, an opencode fork,
# names its shell tool `bash`). The stub rides the baseURL of a custom
# `rfstub` provider in KILO_CONFIG_CONTENT, the env the CLI reads its config
# from, with its own API key, so no login or API key of yours is read and every
# model the run consults — the session model and the title-generation
# small_model — is the stub. SHELL=/bin/bash matters here as nowhere else:
# kilo runs each command in `$SHELL -c`, and only a bash shell reads BASH_ENV
# (a dash SHELL leaves the route silent; with SHELL unset kilo resolves a bash
# itself). bash_env.sh is the script exactly as Hive renders it
# (TestRepeatFailureKiloBashEnvGolden); this script only fills in the record
# path. Writes `kilo --version` and the records the run produced to
# evidence.txt, which TestRepeatFailureKiloHarnessEvidence checks.
#
# One non-model network call remains and reads no credentials: kilo fetches
# its public models listing at startup (unauthenticated, in the cleared
# environment), whatever KILO_DISABLE_MODELS_FETCH is set to on 7.5.6.
#
# Needs kilo, python3 and bash 4 or newer. Runs with a cleared environment in
# a throwaway HOME (and XDG tree) under $TMPDIR, so no login or API key of
# yours is read and the only model endpoint is the stub.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/rf-kilo.XXXXXX")
stub=
trap '[ -z "$stub" ] || kill "$stub" 2>/dev/null; rm -rf "$work"' EXIT

RF_TOOL=bash timeout 200 python3 "$here/../stub_provider.py" "$work/port" &
stub=$!
for _ in $(seq 50); do [ -s "$work/port" ] && break; sleep 0.1; done
port=$(cat "$work/port")

mkdir -p "$work/home" "$work/cwd"
sed "s|__RF_RECORD_PATH__|$work/records.jsonl|" "$here/bash_env.sh" > "$work/bash_env.sh"
cat > "$work/config.json" <<JSON
{"model":"rfstub/rf-stub","small_model":"rfstub/rf-stub","autoupdate":false,"provider":{"rfstub":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://127.0.0.1:$port/v1","apiKey":"{env:RF_STUB_KEY}"},"models":{"rf-stub":{}}}}}
JSON

version=$(env -i PATH="$PATH" HOME="$work/home" kilo --version)
# SHLVL=1 as in Hive, which starts kilo from a tmux pane shell.
(cd "$work/cwd" && env -i PATH="$PATH" HOME="$work/home" \
  XDG_CONFIG_HOME="$work/home/.config" XDG_DATA_HOME="$work/home/.local/share" \
  XDG_STATE_HOME="$work/home/.local/state" XDG_CACHE_HOME="$work/home/.cache" \
  TMPDIR="$work" SHELL=/bin/bash SHLVL=1 BASH_ENV="$work/bash_env.sh" RF_STUB_KEY=stub \
  KILO_CONFIG_CONTENT="$(cat "$work/config.json")" \
  timeout 150 kilo run "run the command" </dev/null >/dev/null)
if [ ! -s "$work/records.jsonl" ]; then
  echo "run.sh: the kilo run wrote no record" >&2
  exit 1
fi

{
  echo "# kilo --version"
  echo "$version"
  echo "# stub provider: one bash call, ls /nonexistent"
  echo "# records.jsonl written by Hive's BASH_ENV route: kilo run"
  cat "$work/records.jsonl"
} > "$here/evidence.txt"
cat "$here/evidence.txt"
