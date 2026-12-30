# Runbook: an agent's backend will not authenticate

An agent whose model backend cannot authenticate produces no output, so it
never shows up as a failing task — only as silence. Crux tracks this per agent
as `BackendAuth` (`crux.BackendAuthState` in `backend_auth.go`): the coarse
state, when it became true, and the offending pane line. Only failures that
mean "this agent's backend will not authenticate again without an operator"
change the state; the runtime's transient provider errors (rate limit,
overloaded, retrying, a 5xx) deliberately never do, so a status here is never
a blip that fixes itself on the next request — except by clearing, below.

This runbook is written for an embedder running `crux serve` (or the Go API)
without Hive's dashboard. For the broader "one agent is not working" path,
including the watchdog pane classes, see
[agent-not-working.md](agent-not-working.md). Commands below reach the server
the same way that runbook describes: `crux --server "$CRUX_SERVER"` (or
`CRUX_SERVER` in the environment), curl over the socket.

## 1. Read the status

`crux ps` does not carry it: the wire `Process` projection does not include
the field. The per-agent snapshot does — it returns the full `crux.Process`,
so the state is at `process.BackendAuth`:

```sh
curl -s --unix-socket "$CRUX_SOCKET" http://localhost/v1/agents/NAME/snapshot \
  | jq '.process.BackendAuth'
```

```json
{"status": "forbidden", "since": "2026-12-30T09:14:02Z", "lastError": "403 Forbidden"}
```

`status` is empty or `"ok"` when no auth-shaped failure has been classified.
`since` marks when the agent FIRST entered this failure state (it is preserved
across repeated observations of the same status and resets only when the
status changes). `lastError` is the offending pane line, truncated to 200
characters. Add `--token`/`CRUX_TOKEN` when the server listens on TCP rather
than a socket. `GET /v1/snapshots` returns the same `process.BackendAuth` for
every agent at once.

Two coarser surfaces answer related questions:

- `GET /v1/backends/{backend}/auth` — `{backend, available, known}`: whether
  that backend's credential can put an agent to work, for the whole backend
  rather than one agent.
- `GET /v1/agents/{name}/supervision` — `credential_refreshable` and
  `credential_known` (`AgentCredentialRefreshable`): whether this agent's
  Claude credential can be refreshed without a human login. `known` is false
  for every non-Claude backend — crux claims no verified idle-refresh path
  for them — and the value is false whenever the status is `revoked`,
  however the credential file reads.

Over the Go API the same evidence is `Runtime.GetStatus(name).BackendAuth`
(or `AllStatuses()`), and `crux.RollUpProviderStatus` rolls agents' evidence
up per provider into `auth_state` / `availability_state` with
`next_action` text built from the status names alone (no credential
material). A provider that is `needs-login` is an auth problem; one that is
`usable` but `quota-exhausted` or `unavailable` is not, and a login will not
fix it.

The watchdog pane class `auth-required` (a login or credential screen on the
pane) is a related but separate signal: it is what the pane looks like, while
`BackendAuth` is what the provider's answer meant. Either can be set without
the other.

## 2. Pick the remedy by status

| Status | Meaning | Action |
| --- | --- | --- |
| `unlicensed` | An entitlement failure: the pane line says the account is "not licensed" (a Copilot 403 renders exactly this). The credential itself may be fine | Check the seat or entitlement with the provider (for Copilot, the seat at <https://github.com/settings/copilot>). If it is active, the stored token may belong to an account that lost it: replace the credential — for Copilot `PUT /v1/credentials/copilot` with a token from a licensed login; for Claude complete a new sign-in and `POST /v1/credentials/claude/reload` |
| `token-expired` | A recognized credential rejection: the pane line carries a 401, an "unauthorized", "bad credentials", "invalid api key" or "token expired" wording | For Claude, check `GET /v1/agents/NAME/supervision`: `credential_refreshable: true` means a restart heals it — `crux stop NAME` then `crux run -detach NAME` — so the CLI redeems the refresh grant. Otherwise a human must log in: complete the device flow in the pane and hand the code to `POST /v1/agents/NAME/login-code`, or re-authenticate the shared credential and `POST /v1/credentials/claude/reload` |
| `revoked` | The provider rejected a stored Claude login on a live check while the credential file still looked valid: an unexpired access token answered 401. The grant behind the file is dead; it is never refreshable, whatever `credential_refreshable` says | Sign in to Claude again — a restart only re-reads the same dead credential. After the new credential is in place, `POST /v1/credentials/claude/reload`; agents still sitting at a login prompt are restarted once within the sign-in window even when their restart budget is spent |
| `forbidden` | An auth-class denial whose specific cause the pane does not reveal — a bare 403 with no "not licensed" and no credential-rejection wording, or a model-access entitlement denial. Crux reports it as its own state rather than guessing between a revoked seat, an org policy and a stale token | Read `lastError` and `crux logs NAME` to see which credential or model was refused before re-logging in. If the line names a model, the configured model is not entitled to this account or key: change the agent's model or backend. An org-policy denial is not fixed by a new login |
| `unreachable` | The inference backend is down or unroutable — the generic API-error class, including the "inference backend unreachable" text a self-hosted LLM gateway renders | Check the backend's own health and the network path from the server; a re-login does not help. For gateway backends (litellm, vLLM, llm-d, watsonx) also check the API key and endpoint in the server's config |
| `quota` | The provider is refusing calls on quota | Wait for the window to reset, add quota, or move the agent to another backend. Do not restart agents in a loop: the credential is fine |

## 3. Verify recovery

Nothing needs to be reset by hand: the state clears on its own when the
watchdog next checks a pane and finds no provider error, which is crux's only
evidence that the backend authenticated again.

1. The snapshot's `process.BackendAuth.status` is `ok` (or empty) and stays
   so across two checks a few seconds apart.
2. The agent completes a turn: `crux --server "$CRUX_SERVER" kick NAME
   "status check"` and watch `crux logs -f NAME`. A clean status alone is the
   watchdog's check passing, not proof the agent can work.

If the status is still failing after the credential was replaced and an
agent restarted once, collect `process.BackendAuth.lastError` per agent and
escalate with it; do not keep re-running the login.

## 4. What not to do

- Do not restart agents in a loop on `revoked` or `quota`: a restart re-reads
  the same dead credential, and quota is not an auth failure.
- Do not treat `quota` or `unreachable` as login problems; a fresh login
  cannot fix either.
- Do not paste tokens or `lastError` lines into issues or chat without
  reading them first: `lastError` is a truncated pane line and may carry
  sensitive text.
- Do not script keepalive calls or copy credential files between agents to
  keep a provider "warm": crux is not a credential refresh authority for any
  provider.
