#!/usr/bin/env python3
"""Run with python3 run.py on a host with aider-chat and /bin/bash >= 4.

Exercise Aider's own /run command in a disposable home. It needs a tty
to invoke $SHELL -i -c. /run is local, so no model server or key is needed.
Aider may still check for updated model metadata on startup.
"""

import json
import os
from pathlib import Path
import pty
import shlex
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent
COMMAND = "ls /nonexistent"


def render(name, **paths):
    # Replace only the quoted path literals in Crux's rendered files.
    script = (HERE / name).read_text()
    for token, path in paths.items():
        script = script.replace(f"'{token}'", shlex.quote(str(path)))
    return script


def main():
    with tempfile.TemporaryDirectory(prefix="rf-aider-") as work:
        home = Path(work)
        record = home / ".hive/repeat-failure/records.jsonl"
        record.parent.mkdir(parents=True)
        script = record.parent / "bash_env.sh"
        script.write_text(render("bash_env.sh", __RF_RECORD_PATH__=record))
        bashrc = render("bashrc", __RF_SHARED_RC__=home / "shared.rc", __RF_SCRIPT__=script)
        (home / ".bashrc").write_text(bashrc)

        env = {
            "HOME": work, "PATH": os.environ["PATH"], "SHELL": "/bin/bash",
            "LITELLM_LOCAL_MODEL_COST_MAP": "True",
        }
        version = subprocess.check_output(
            ["aider", "--version"], cwd=home, env=env, text=True, timeout=60
        )
        args = [
            "aider", "--no-git", "--no-analytics", "--no-check-update",
            "--no-show-release-notes", "--no-show-model-warnings",
            "--model", "gpt-4o", "--yes-always", "--message", f"/run {COMMAND}",
        ]
        master, slave = pty.openpty()
        try:
            subprocess.run(args, cwd=home, env=env, stdin=slave, check=True, timeout=60)
        finally:
            os.close(slave)
            os.close(master)

        records = record.read_text()
        result = json.loads(records)
        if result["raw_command"] != COMMAND or result["exit_code"] != 2:
            raise SystemExit(f"unexpected command record: {records}")

        # With no tty, Aider runs /bin/sh -c, which skips the guarded .bashrc.
        subprocess.run(args, cwd=home, env=env, stdin=subprocess.DEVNULL, check=True, timeout=60)
        if record.read_text() != records:
            raise SystemExit("unexpected record from the no-tty run")

        evidence = f"# aider --version\n{version}# /run {COMMAND} with a tty\n{records}"
        (HERE / "evidence.txt").write_text(evidence)
        print(evidence, end="")


if __name__ == "__main__":
    main()
