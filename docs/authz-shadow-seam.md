# The authz shadow seam: design record and phase status

The `authz` package is the seam for one authorization decision point: a
pure, in-process evaluator (`authz.Decide`) that mirrors a decision an
existing gate already makes, plus a shadow recorder (`authz.Shadow`) that
compares the two and keeps one versioned decision event per call on a
bounded stream. It is **shadow mode only**: off by default
(`HIVE_AUTHZ_SHADOW`), enforcing nothing. No caller reads a `Decision` to
allow or refuse an action; the existing gate remains the only authority,
so enabling or disabling the shadow changes no behaviour
(`TestBrokerShadowChangesNoBehaviour` pins that).

This page is this repository's record of the seam: what shipped, where the
migration stands and who decides its next step. Crux has owned the package
since the module sync retired ([#192]); before that it arrived in the last
sync commit touching `authz` (eff3b0b1, 2026-11-18) and has had no commit
since. The full design it is phase 0/1 of lives in Hive's v6 tree as the
historical proposal:
[`src/docs/design/authorization-decision-point.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/design/authorization-decision-point.md),
written for RFC [hivecommons/hive#18988]. That RFC was closed by the
close-on-merge automation when the design *document* merged
(hivecommons/hive#18997), not when the enforcement phases were decided —
the design doc says "The RFC stays open until the enforcement phases are
decided" — so the enforcement decision has no open vehicle in either
repository. The live vehicle in this repository is the keep/drop tracker
[#483](https://github.com/hivecommons/crux/issues/483) (the
[#227](https://github.com/hivecommons/crux/issues/227) /
[#444](https://github.com/hivecommons/crux/issues/444) /
[#474](https://github.com/hivecommons/crux/issues/474) pattern), filed
per the decision on [#479](https://github.com/hivecommons/crux/issues/479)
(option A: file the tracker and own the design record here, rather than
ruling the seam Hive-coupled plumbing in the roadmap or removing it now).

## What shipped

The seam covers exactly one gate: the push broker's changed-files guard
(`pushbroker/protected.go` — an empty push is refused first, then a push
that touches a protected path). When `HIVE_AUTHZ_SHADOW` is true, the
broker reports that guard's verdict to `authz.DefaultShadow()` after the
guard has decided; the shadow re-derives the decision with `authz.Decide`,
records one `v1` event and logs a divergence. The evaluator's path
matching is written independently of `pushbroker.ProtectedPathViolations`
on purpose, so drift between the two is caught by the parity tests
(`TestParityPushBrokerChangedFiles`, `TestParityPushBrokerPathShapes`) and
the live divergence counter rather than hidden by a shared function.

As built:

- **Default off.** Unset, empty or unparseable `HIVE_AUTHZ_SHADOW` is off.
  Off records nothing and allocates nothing: the broker holds a nil
  recorder, and every method on a nil `*Shadow` is a safe no-op.
- **Enforces nothing.** The broker calls the shadow after the guard has
  returned its verdict and never reads a result back. A recorder panic is
  recovered and counted. The stream bound is `HIVE_AUTHZ_SHADOW_BUFFER`
  (default 1000, capped at 10000) and evictions are counted.
- **Fail closed is written down, not applied.** `authz.Decide` returns a
  deny with `authz_error` for an evaluator panic, `missing_attribute` for
  a missing repo or branch, and `unsupported_action` for an action with no
  rule; tests pin that. In this phase a shadow deny the guard did not
  issue is a divergence log line only.
- **Attributes only.** An event carries the agent name, repo, branch, a
  count of changed paths and a count of matched paths. Free-text
  attributes are scrubbed for credential shapes, stripped of control
  characters and cut to 256 bytes. No path list, body, diff or credential
  is in the event type (`TestShadowEventCarriesAttributesOnly`).
- **Policy version.** The event's `policy_version` is the floor version
  plus a short digest of the protected path list in force, so a per-call
  override of the list is visible in the record.
- **A sink seam, unwired.** `authz.Sink` is the optional interface a later
  phase uses to hand events to a durable destination; nothing configures
  one today. The stream is in memory, bounded and lost on restart, so the
  design's volume question (what do allows cost in events and bytes?)
  cannot be answered by turning the flag on.

## Phase status

The migration the design proposes is five independently shippable phases;
every phase before the last starts in shadow mode. Adapted from the design
record's table, with this repository's paths:

| Phase | Status |
|---|---|
| 1. Types and schema | **Shipped for one gate.** `authz` has `Request`, `Decision`, the `v1` event, and a rule id and reason code for the push broker's changed-files guard only. The registry for the other gates is not written. |
| 2. Decision events behind a flag | **Started, one gate.** With `HIVE_AUTHZ_SHADOW=true` the push broker's changed-files guard emits one event per call to a bounded in-memory stream (`HIVE_AUTHZ_SHADOW_BUFFER`, default 1000, evictions counted). The proxy, the relays, the rest of the broker and the volume probe are not done, and there is no persistent stream or sink wiring yet, so the volume question stays open. |
| 3. Seam in shadow | **Started, one gate.** `authz.Decide` re-derives the broker's changed-files decision after the guard has decided, and a difference is counted and logged as a divergence. Parity is covered by `TestParityPushBrokerChangedFiles` and `TestParityPushBrokerPathShapes` over the broker's existing cases. The proxy mode table, GraphQL, Linear, the relays and tool approval have no evaluator yet. |
| 4. Enforce through the seam | Not started. Nothing reads a `Decision` to allow or refuse an action. |
| 5. Operator rules and credentials | Not started. |

## The decide question

Tracker [#483](https://github.com/hivecommons/crux/issues/483) owns the
decision: **extend the shadow to a second gate with a persistent event
sink** (answering the volume question the design says phase 2 exists to
measure), **or drop the package** (remove `authz/` and the pushbroker
shadow wiring; the existing gates stay the only authority, as they already
are). It re-decides on movement — a named owner committing to the
enforcement phases — or on 2027-06-29, whichever comes first. Until then
the seam is parked: not a mechanism (it is outside the roadmap's
genericity gates and stability bar, which scope to `effectledger`, `audit`,
`gate` and `sandbox/profile.go` only), not supported surface, and not
pending engineering.

## Scope notes

The package is a leaf on purpose: the proxy and the push broker live in
the same module and must be able to import it, so it imports nothing from
them (only `logscrub`). Reason codes that exist in the proxy keep their
spelling (`proxy/denial_message.go`); the new ones are namespaced to the
broker or the seam. `EffectHold` is part of the schema from the start so
later phases add no new effect, but no built-in rule returns it in this
phase. Parity with the existing gates is proven from an external test
package (`authz/parity_test.go`).

[#192]: https://github.com/hivecommons/crux/issues/192
[#479]: https://github.com/hivecommons/crux/issues/479
