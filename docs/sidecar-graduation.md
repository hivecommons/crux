# Sidecar graduation checklist

Refs [#234](https://github.com/hivecommons/crux/issues/234). The decision
this checklist ends in was left unchecked when the staged-split tracker
([hivecommons/hive#14138](https://github.com/hivecommons/hive/issues/14138))
closed on 2026-10-26: *does Hive consume the serve API (sidecar `crux
serve`) or stay in-process with the API for other consumers?* Until that
decision is taken, in-process stays the default of `runtime.New`
(`config.DefaultMode`) and of Hive.

**Status: criteria defined; G1 to G3 met, G4 to G7 deferred.** "Proven" meant
nothing while this table did not exist. From here, the sidecar mode
graduates when every box below is checked, and only then is the flip
decided — and the decision may still come out "don't flip": option B
(record in-process as Hive's permanent default and keep `crux serve`
documented as the surface for external integrators) stays open all the way
down the list. Taking option B closes this checklist with the README
reworded, not the mode switched.

A box is checked only with its evidence named in this file: the test that
ratchets it, the conformance table, or the window report. Nothing is
checked on expectation. Graduation does not remove the in-process mode,
and `crux serve` stays a supported surface for external integrators either
way.

## Deferral of G4 to G7

Decided by the maintainers on 2026-12-29
([#467](https://github.com/hivecommons/crux/issues/467)): Hive stays
in-process for the v6→v7 cutover, and G4 to G7 are deferred. No work item
is filed for G4 or G5 and no G6 window or canary is started. The rows below
stay open, unchanged, as the criteria the flip is judged by.

The deferral ends at whichever comes first:

- **2027-06-25**, when the maintainers take the G7 decision — flip, or
  option B (record in-process as Hive's permanent default and close this
  checklist) — and record it here with the date; or
- **a host needing Crux in a separate process** — Hive or another host
  that has to run Crux out of its own process — which reopens G4 to G6 as
  work ahead of that date.

Deferring has a cost the decision accepted: while Hive stays in-process,
the last 12 `cmd/hive` re-export rows named in G7 stay.

## The checklist

### G1. Reachability — every `crux.Runtime` method is served over the API

- [x] `api.RuntimeRoutes` maps every `crux.Runtime` method to its route.
  `TestParityInterfaceVersusRouteTable` (`api/client/client_test.go`) holds
  the interface and the table to each other in both directions and pins
  `*client.Runtime` to exactly the interface's method set;
  `TestEveryRouteIsRegistered` (`serve/families_test.go`) walks the table
  and asserts every route is registered. Both run on every CI run, so a
  method added without a route fails the build, not the graduation.

### G2. Wire round-trip — every method crosses a real `serve.Server`

- [x] `TestEveryMethodReachesTheRuntime` (`api/client/client_test.go`)
  drives each `crux.Runtime` method through `client.Runtime` into a
  `serve.Server` over HTTP and checks the same call was recorded on the far
  side. One exemption, named by the test's `localOnly` set: the five
  `Start*` Background loops and `SetKickObserver` never cross the wire (the
  loops run in the serving process; the observer subscribes to the event
  stream), and the test asserts the Background loops were not recorded.
  The serve package's per-family route tests and the `crux serve`
  smoke in CI cover the server half. This proves the call crosses the wire
  with its arguments intact — not that the behaviour behind it matches the
  in-process runtime, which is G3.

### G3. Behavioural parity — the conformance suite passes over the API

- [x] `TestCruxSidecarParity` (`conformance/sidecar_test.go`) runs
  `conformance.Run` with `Backend: "crux-api"` and `Runtime` a
  `client.Runtime` over a real `serve.Server` on HTTP, wrapping the same
  runtime, fixtures and declarations as the in-process Crux baseline
  (`TestCruxBaseline`, `conformance/crux_baseline.go`), and runs the
  baseline beside it. It requires the two reports to agree row for row:
  the same verdict for every requirement, every priority requirement
  passing, and every requirement the baseline passes on probe evidence
  (R11 to R14) passing on probe evidence over the wire too, so a probe
  that silently skipped on the sidecar cannot fall back to its
  declaration and hide a wire gap. No gap needed accepting. It runs on
  every CI run. The suite's scope bounds what this proves: the probes
  exercise kick refusal, the kick-log archive, definition read-back and
  the authorization gates; the remaining priority rows rest on source
  declarations, which do not depend on the transport. Behaviour outside
  the suite is G4 to G6.

### G4. Host dispositions — every in-process-only setter has an outcome

- [ ] `api.HostSetters` gives every `crux.Host` setter a disposition
  (route, callback, event, config or in-process-only), kept honest by
  `TestParityHostVersusSetterTable`. The in-process-only rows each need one
  of: a wire path, an accepted difference recorded here, or a ruling that
  Hive does not need it in sidecar mode. The rows today are
  `SetSpanStarter`, `SetSandboxGitHubReadRelay`,
  `SetSandboxInferenceRelay` and `SetAdvisorEnabledResolver`,
  `SetAdvisorRolesResolver`, `SetRepeatFailureEnabledResolver`,
  `SetRepeatFailureConfigResolver` (`api/host_setters.go`).

### G5. Supervision and shared facilities

- [ ] `config.Supervision` names who keeps `crux serve` alive
  (`CRUX_SUPERVISE`: `child` or `external`). Child supervision already
  exists: `runtime.Supervisor` (`runtime/supervise.go`) spawns the
  `crux serve` binary, waits for its health route (bounded by
  `ReadyTimeout`, killing a child that never answers) and restarts it with
  a backoff that doubles up to `MaxBackoff`; it is tested in
  `runtime/supervise_test.go`, documented in `docs/MODULE.md`, `child` is
  the sidecar default (`config/mode.go`), and Hive constructs and runs it
  host-side today. The open item is the wiring: `newSidecar`
  (`runtime/runtime.go`) only constructs the client and never consults
  `cfg.Supervise`, so `runtime.New` itself supervises nothing. Either wire
  `cfg.Supervise` into `runtime.New` (under `child`, run the existing
  `runtime.Supervisor`) or record here that graduation keeps supervision
  host-side — the host constructs and runs `runtime.Supervisor` itself, as
  Hive does today — with the runbook steps an operator follows.
- [ ] `WithSharedSessionPool` refuses sidecar mode (`runtime/runtime.go`):
  the Hub's session-slot lease contract has no sidecar form. Record whether
  Hive needs it in sidecar mode, or implement the same lease contract.

### G6. Operational window — one Hive workload runs sidecar-mode for real

- [ ] One Hive lane or canary runs `CRUX_MODE=sidecar` against a
  `crux serve` for a fixed window (14 days), with the period, the workload
  and every parity-relevant divergence recorded here or in a linked Hive
  issue. A window with no recorded evidence does not count.

### G7. The flip decision

- [ ] The item carried from
  [hivecommons/hive#14138](https://github.com/hivecommons/hive/issues/14138):
  does Hive consume the serve API (sidecar `crux serve`) or stay in-process
  with the API for other consumers? The last 12 `cmd/hive` re-export rows
  (`Manager`, `NewManager`, `WatchdogFleet`, `RunAgyTurn`, `ResumeHandle`,
  `PRCreator`, …) only go away under the sidecar option. Decided by the
  maintainers once G1–G6 are met or their gaps are explicitly waived, and
  recorded here with the date. If the answer is "flip", name the Hive
  release that switches; if it is "don't flip", reword the README per
  option B and close this checklist.
