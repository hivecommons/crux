# tmux history retention at 50 concurrent agent sessions (2026-12-19)

[Issue #203](https://github.com/hivecommons/crux/issues/203), the follow-up to the [session layer research](session-layer-research.md) for [#202](https://github.com/hivecommons/crux/issues/202), asks what `history-limit` agent tmux sessions should be created with. The research found tmux itself nearly free (0.08 MiB per session on a shared server, 3.9 MiB RSS per isolated server) and named the 50000-row default retention as the tuning target.

**Outcome:** the default moves from 50000 to 20000 rows (`defaultTmuxHistoryLimit` in [`agent/manager.go`](../agent/manager.go)). `HIVE_TMUX_HISTORY_LIMIT` keeps overriding it in either direction, and raising it above the default now also deepens the full-log capture (`fullLogCaptureDepth` in [`agent/manager_tmux_capture.go`](../agent/manager_tmux_capture.go)), so `HIVE_TMUX_HISTORY_LIMIT=50000` restores the previous behaviour exactly.

## What retention costs

Measured with [`scripts/tmux-history-bench.py`](../scripts/tmux-history-bench.py) in a Linux container (Debian trixie, tmux 3.5a, kernel 6.8, 8 vCPU, cgroup v2), 50 sessions per run, each created the way [`newSessionCommands`](../agent/manager_tmux.go) does: `-f /dev/null`, private socket, `set-option -g history-limit N ; set-window-option -g alternate-screen off ; new-session -d -x 500 -y 50` (the `-x` column count is the `HIVE_TMUX_PANE_WIDTH` default; see the width override below). Every session ran a Pluk-style `pipe-pane -o` transcript; 10 of the 50 also had an attached 500×50 client draining output, standing in for browser clients. Each pane was filled past its limit (limit + 5000 logical lines) so the numbers below are for a fully populated history. Two repetitions per cell; the two agreed to within 1% on memory and retained lines, so one value is shown with the p95 range across both.

Memory is tmux server PSS (proportional set size from `/proc/<pid>/smaps_rollup`), which charges shared pages once, summed over the 50 servers (separate) or the one server (shared) and divided by 50. RSS is reported where it differs materially. cgroup `memory.current` is the whole container including the 50 Python workers (about 9 MiB each) and the clients, measured against an 8 MiB empty-container baseline.

| history-limit | Layout | Idle PSS / session (MiB) | Populated PSS / session (MiB) | Populated RSS total (MiB) | cgroup total (MiB) | Full-log capture p50 / p95 (ms) | Watchdog capture (2000 rows) p50 / p95 (ms) | Burst to fill (s) |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 10000 | separate (per-UID model) | 1.32 | 10.23 | 715 | 1030 | 34–58 / 131–351 | 10–15 / 41–122 | 10.6–10.9 |
| 20000 | separate | 1.32 | 17.84 | 1095 | 1467 | 57–63 / 398–693 | 9–11 / 82–128 | 19.3–30.2 |
| 50000 | separate | 1.32 | 40.66–40.83 | 2240 | 2790 | 110–113 / 767–880 | 8 / 49–93 | 57–93 |
| 10000 | shared | 0.08 | 8.02–8.09 | 406 | 913 | 43–71 / 233–541 | 13–19 / 89–164 | 6.3–8.8 |
| 20000 | shared | 0.08 | 15.85–15.87 | 796 | 1360 | 43–87 / 389–806 | 8–12 / 34–126 | 20.7–28.6 |
| 50000 | shared | 0.08 | 37.35–39.04 | 1913 | 2646 | 79–91 / 185–835 | 7–8 / 15–41 | 31.7–61.9 |

Reading the table:

- **Retained history, not the server, is tmux's footprint.** An empty isolated server is 1.3 MiB PSS; the same server holding 50000 rows of 93-column text is 40.7 MiB. Per 1000 retained rows tmux costs about 0.76–0.80 MiB per session for the ~93-column lines used here (tmux stores only the cells a row uses, so wider TUI output costs proportionally more). At 50 agents, 50000 rows is 2.0 GiB of tmux memory against 0.9 GiB at 20000 and 0.5 GiB at 10000.
- **Shared versus separate servers only matters when histories are empty.** Populated, the two layouts are within 2–3 MiB per session; the per-UID isolation the runtime requires costs about 1.2 MiB per agent and is not the lever.
- **Full-log capture time scales with retention.** `capture-pane -p -J -S -<limit> -E -` p95 falls from 770–880 ms at 50000 to 400–690 ms at 20000 and 130–350 ms at 10000 (all 50 sessions being captured back to back, three times each). The watchdog's 2000-row capture (`tmuxCaptureLines`) is 7–15 ms p50 at every setting; its p95 tracks how busy the server is, not the limit.
- **Attached clients and Pluk cost nothing measurable in tmux.** With 10 clients attached, server PSS moved by less than 1.3 MiB total; each client process is about 1.1–1.3 MiB PSS. The pipe-pane transcripts received every emitted line (55006 of 55006 at 50000) at every setting. Startup (new-session through a `display-message` PID query) is 12–64 ms p50 and under 0.6 s p95 even with 50 servers starting in sequence; it does not depend on the limit.
- **Filling 50000 rows is CPU-heavy.** The burst that fills the history took 57–93 s at 50000 on separate servers against 10–11 s at 10000, with tmux CPU peaking above 300% of one core; most of that is scrolling 500-column rows out of the grid and the 10% history trims below.

Idle CPU was below the clock-tick resolution (0%) at every setting once the workers paused.

## Two things `history-limit` does that the previous default hid

- **It counts rows, not logical lines.** One line in 50 of the workload is 1200 columns and occupies three rows of a 500-column pane. `capture-pane -J` joins them back, so a 20000-row history yields about 19230 joined lines. Output wider than the pane shortens retention in proportion.
- **tmux frees 10% of the history each time it hits the limit** (`grid_collect_history` in tmux's `grid.c`), so a saturated pane retains between 90% and 100% of the configured rows: 45400 joined lines at 50000, 19246 at 20000, 9246 at 10000 in these runs. A consumer that needs N rows should configure about 1.1 × N.

## Fidelity at each setting

Every session in every run passed these checks on its full-log capture, and the 2000-row watchdog capture at each setting held the same tail (ending in `DONE`, with the paste echo present):

- 1200-column lines were returned as single joined lines by `-J`, at 10000, 20000 and 50000 alike.
- Unicode (CJK wide characters, combining Latin, `✓`, an emoji) survived unchanged in every retained line.
- ANSI-coloured lines came back as plain text with no escape bytes (`capture-pane -p` without `-e`).
- An alternate-screen episode (`\e[?1049h`, clear, cursor positioning, `\e[?1049l`) rendered inline, as agent sessions run with `alternate-screen off`; its `\e[2J` discards up to one screen (50 rows) from history, which is a property of the TUI, not of the limit.
- Bracketed paste delivered through `load-buffer` + `paste-buffer -p -r -d`, the user-session path, arrived wrapped in `\e[200~` … `\e[201~` with its Unicode payload intact. The harness waits for the pane to show the prompt before pasting; pasting before tmux's parser has seen `\e[?2004h` yields an unbracketed paste, which is the same race a human would hit and is independent of the limit.
- The oldest retained line was where the 90–100% rule above predicts.

What a lower limit changes for consumers:

| Consumer | Rows it reads | Effect of 50000 → 20000 |
| --- | --- | --- |
| Watchdog, prompt dismissal, kick classification (`CapturePane`) | 2000 (`tmuxCaptureLines`) | None; identical captures at every setting. |
| Browser copy-mode scrollback (ttyd) | up to the limit | Scrolls back 20000 rows instead of 50000. |
| Full-log download / view (`CaptureFullLog`) and the per-kick archive (`archiveKickLogLocked`) | whole retained history | A single kick that emits more than ~18000 rows of 500-column output between kick rotations (history is cleared per kick) archives its newest ~18000–20000 rows instead of ~45000–50000. |
| Pluk transcript (`pipe-pane -o`) | not history | None; the pipe receives every byte regardless of the limit. |
| CLI transcript kick logs (`HIVE_KICK_LOG_SOURCE=transcript`) | not history | None. |

## Kick-log archive settings

The per-kick archive written by `archiveKickLogLocked` is configured by three environment variables on the hive process. Each is read once when the Manager starts.

| Variable | Default | Meaning |
| --- | --- | --- |
| `HIVE_KICK_LOG_DIR` | `/data/logs/kicks` | Root directory for per-kick archives. Each agent gets its own subdirectory. Unset or empty uses the default. |
| `HIVE_KICK_LOG_RETENTION` | `10` | Number of archived kick logs kept per agent; the oldest are pruned first. `0` disables archiving entirely: no files are written and nothing is pruned. |
| `HIVE_KICK_LOG_MAX_BYTES` | `67108864` (64 MiB) | Per-agent cap on the total size of that agent's archived kick logs. When the total exceeds the cap, the oldest archives are pruned until it fits. The newest archive is always kept, even if it alone exceeds the cap. |

A value that is not an integer, or is negative, is silently ignored and the default applies. For `HIVE_KICK_LOG_RETENTION`, `0` is a valid value and turns archiving off; for `HIVE_KICK_LOG_MAX_BYTES`, the value must be positive. Archive directories are created owner-only (`0700`) and files are `0600`, because raw pane content may hold secrets.

## Recommendation and decision

Decision taken by hive: set `defaultTmuxHistoryLimit` to 20000 and keep `HIVE_TMUX_HISTORY_LIMIT` as the override.

- 20000 keeps ten times the watchdog window and twice the per-kick archive depth that 10000 would, while cutting the fully populated tmux footprint by 23 MiB per agent (1.1 GiB at 50 agents) and halving full-log capture p95. The further 7.6 MiB per agent that 10000 would save (0.4 GiB at 50) is small next to the 80–110 MiB each pi process costs and would halve the archived depth of long kicks again.
- The saving only materialises for sessions that actually fill their history: an agent whose kick produced 5000 rows costs the same under either limit. The limit caps the worst case, which is exactly the case the hive-lite 67-session host hit.
- Operators who want the previous archive depth set `HIVE_TMUX_HISTORY_LIMIT=50000` on the hive process; `fullLogCaptureDepth` follows it so full-log downloads and kick archives return the whole retained buffer, as before. Lowering it below 20000 leaves the full-log capture asking for 20000 rows, which tmux satisfies with whatever is retained.
- The pane WIDTH has its own override of the same shape: `HIVE_TMUX_PANE_WIDTH` on the process that owns the Manager sets the column count every pane is created with — agent panes and dashboard user session panes alike, on tmux and on `crux-tmux` ([which takes the same command line](crux-tmux.md)). The default is 500 (`defaultTmuxPaneWidth` in [`agent/manager.go`](../agent/manager.go)): a detached session gets tmux's 80×24 default, and the agent CLI truncates its tool-call lines to the pane it sees at render time, so an 80-column pane permanently loses the tail of long commands from the scrollback ([hivecommons/hive#3878](https://github.com/hivecommons/hive/issues/3878)); `capture-pane -J` rejoins wrapped lines but cannot recover characters the CLI never emitted. A value that is not a positive integer (empty, zero, negative or non-numeric) is silently ignored in favour of the default, as `HIVE_TMUX_HISTORY_LIMIT` also ignores its invalid values. Like `history-limit`, the width is applied at pane creation, so a change reaches only sessions created after it; `HIVE_TMUX_PANE_WIDTH=80` reproduces the old 80-column rendering.

Regression coverage: `TestNewSessionCommandsRaisesHistoryBeforePaneCreation` pins the new default into the `set-option` that precedes pane creation, `TestDefaultTmuxHistoryLimitCoversFullLogCapture` keeps the full-log floor at or below the default, `TestFullLogCaptureDepthFollowsRaisedHistoryLimit` covers the raised-override path, and `TestUserSessionCaptureCapsLines` checks a user session's scrollback read follows the same cap. The width knob is covered the same way: `TestTmuxPaneWidthEnvOverride` pins its parsing (unset/zero/negative/garbage falls back to the default) and `TestPaneWidthAccommodatesRealisticToolCalls` keeps the default wide enough that realistic tool invocations are not clipped.

## Reproducing

```sh
docker build -t crux-tmux-bench - <<'EOF'
FROM debian:trixie-slim
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends tmux python3 procps && rm -rf /var/lib/apt/lists/*
EOF
docker run --rm -v "$PWD/scripts:/bench:ro" crux-tmux-bench \
  python3 /bench/tmux-history-bench.py --limit 20000 --layout separate --sessions 50 --clients 10
```

The script needs Linux `/proc/<pid>/smaps_rollup` and reads cgroup v2 `memory.current` when present. It starts private tmux servers under its own `TMUX_TMPDIR` and kills them on exit; do not run it on a host with live agent sessions. `--layout shared` puts all sessions on one socket, `--limit` sets the history-limit, `--overfill` sets how far past the limit each pane is filled (default 5000 lines), `--no-pluk` skips the pipe-pane transcript and `--json <file>` appends the full result (every sample, latencies, per-session fidelity failures) as one JSON line.

## Limits of this measurement

- The workload is synthetic: 80-character lines with 1-in-50 wraps, 1-in-10 Unicode lines, 1-in-100 coloured lines, one alternate-screen episode and one bracketed paste per session. Real CLIs redraw with cursor movement and draw wider rows; tmux memory per retained row scales with the columns a row uses, so a TUI drawing 500-column frames would cost up to five times the per-row figure above, which makes the cap more valuable, not less. The owner-authorized Rex pilot in hive-lite can rerun the same script's checks against pi output to put a real per-row figure on it.
- Separate servers shared one UID with 50 private sockets, as in the #202 experiment. Multi-UID `su-exec` adds process-launch cost to each capture but no tmux memory.
- Kernel 6.8 in a Rancher Desktop VM; absolute capture latencies will differ on production hosts, the ratios between settings should not.
