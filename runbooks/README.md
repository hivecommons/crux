# Runbooks

Start here when something is wrong with a Crux release or a running server.

| Symptom | Runbook |
| --- | --- |
| OpenTelemetry signals show errors, rejections, slow requests, or retries | [signals.md](signals.md) |
| `crux serve` is down, `/v1/health` fails, the hive callback is unreachable, or an agent is stuck | [agent-not-working.md](agent-not-working.md) |
| An agent is silent and its snapshot carries a `BackendAuth` status (`unlicensed`, `token-expired`, `revoked`, `forbidden`, `unreachable`, `quota`) | [backend-auth-recovery.md](backend-auth-recovery.md) |
| A published release is broken and must be withdrawn or superseded | [release-rollback.md](release-rollback.md) |
| An incident is live and needs a status log | [incident-template.md](incident-template.md) |
| After any incident that reached users | [postmortem-template.md](postmortem-template.md) |

## Planning

[ROADMAP.md](ROADMAP.md) records the mechanisms Crux takes on next and the
boundary it keeps while doing it. It is a planning document, not a runbook.

## Reference

[API-CHANGELOG.md](API-CHANGELOG.md) records every change to the exported
surface of the four mechanism packages (`effectledger`, `audit`, `gate`,
`sandbox/profile.go`), in the release that shipped it. CI enforces the
record: an API change without an entry there fails the pull request
(crux#251).
