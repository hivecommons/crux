# Agent platform primitives Crux provides

This page lists what Crux provides to Hive today, so that any other agent
platform can be compared against it. The test for "is this platform a drop-in
for Crux" is whether it supplies these primitives, not whether it can run an
agent.

Hive sits one level above this list. The ACMM levels, the stage-label state
machine, the governor and drift detection are Hive's own logic and stay in
Hive. Crux records what happened and the driver decides what it means.

## Must have

Hive's behavior breaks without these.

| # | Primitive | What it means in Crux |
|---|---|---|
| 1 | Agent as a definition | A portable YAML definition: backend, model, role, `clearOnKick`. Context is cleared between kicks, so context stays with the project and not the agent. |
| 2 | Real CLI agents | Copilot, Claude, Codex, Gemini, Bob and others run as managed CLI sessions, not only as inference endpoints. Includes kick delivery, prompt templating and `AGENTS.md` injection. |
| 3 | Lifecycle supervision | Start, observe, nudge, stall and crash-loop recovery, stop. |
| 4 | Contained runs | Pinned worktree checkouts, a sandboxed command with a real exit code, a podman or Kubernetes Job backend. |
| 5 | Policy at the tool boundary | A MITM proxy, tool approval, and a push broker, so agents never hold credentials. |
| 6 | Schema-checked agent steps | The agent's JSON answer is validated against the driver's schema before the driver continues. |
| 7 | Human gates | A recorded human decision before work continues. |
| 8 | Records and replay | Command log, turn signals, a saved run record, an audited restart. After a disconnect the driver asks for the record before acting. |

## Should have

- Observation: watchdog, trajectory, log scrubbing.
- Durable work lanes with claimable delivery and fenced receipts.
- A callback contract for scoped tokens and credentials the host serves.
- OpenTelemetry spans and metrics.

## How Hive uses Crux

Hive reaches everything below it through `crux.Runtime` and nothing else.

- Hive calls `crux.Runtime` (definitions, lifecycle, observer, kicker).
- Crux launches agents through pluk and owns pluk's run and log directories and its session logs.
- Rationguard and promptargs are separate extracted repos. Hive does not import them.

Known exception: Hive's dashboard still reads pluk JSONL logs directly (for
example the inception watcher and `hive-panes`). That is accepted for now. The
target is for those reads to move behind the Crux observer, so that Hive depends
on the runtime alone and a different platform only has to supply the same
observer.

## Parity test

Run one quality kick end to end on the platform under test. It passes when it:

1. clears context between kicks;
2. drives a real CLI agent, not only an inference endpoint;
3. holds no credentials inside the agent;
4. produces a record that can be replayed after a disconnect.

## Where this is defined

- [`MODULE.md`](MODULE.md): the packages and the public surface.
- Design record: `src/docs/design/crux.md` in [hivecommons/hive](https://github.com/hivecommons/hive).
- Integration guide: `src/docs/crux-integration-guide.md` in hivecommons/hive.
