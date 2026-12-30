# Credential custody ledger

This is the in-tree record behind the README's credential bullet and its
tracking epic, [#293](https://github.com/hivecommons/crux/issues/293).
Crux asks Hive for short-lived, scoped GitHub tokens, and Hive holds the
long-lived GitHub key. For each credential path in #293, the ledger
records one of two dispositions:

- **Converted**: the runtime asks the host through the callback seam and
  never holds or refreshes the long-lived secret itself.
- **Accepted**: the path stays host-held on purpose, and this page records
  why.

A path that is neither stays **Open**. A disposition changes only when a
maintainer agrees to it, on #293 or by merging the PR that records it.
The maintainer accepted all five vendor paths on 2026-12-25. They remain
deliberately host-held because the vendors offer no short-lived, scoped
tokens for these logins that the callback seam could mint.

Reopen a row for conversion when its vendor ships such a token or Hive
gains a host-side vendor-credential mint for that login.

## What the seam can mint today

The seam mints two kinds of credential, and neither is a vendor login:

- `callback.TokenMinter.MintToken` (`POST /v1/tokens`) returns a
  **GitHub** token. `MintTokenRequest` carries an agent, repositories, a
  pushbroker tier and a TTL, and nothing else
  ([`api/callback/callback.go`](../api/callback/callback.go)).
- The host's `AgentMinter` capability (`POST /v1/tokens/mint`, routed in
  [`api/callback/server.go`](../api/callback/server.go)) returns a
  short-lived, scoped WIF/OIDC JWT for an agent. The agent presents it
  *alongside* its GitHub App token to a WIF broker; it is not a GitHub
  token itself (`AgentMintIssuer` in [`host_types.go`](../host_types.go)).

The seam also hands out the host's Linear and Bob credentials
(`GET /v1/linear/credential`, `GET /v1/bob/credential`). Those are not on
#293's list, so they are not ledger rows here.

## Ledger

| # | Path | What it holds | Status |
|---|------|---------------|--------|
| 1 | Copilot token store: `Credentials.CopilotToken` / `CopilotTokenSource` / `SetCopilotToken` / `ActivateCopilotToken` (`runtime.go`), `PUT /v1/credentials/copilot`, `Background.StartCopilotSessionRefresh` (`agent/manager_tokens.go`) | The operator's Copilot device-flow user token, kept in process and in the durable file `CopilotUserTokenPath` | Accepted: the host retains the operator's Copilot login. |
| 2 | Claude credential store: `Credentials.ReloadClaudeToken` / `ClaudeCredentialCandidatePaths` (`runtime.go`), `GET /v1/credentials/claude`, `POST /v1/credentials/claude/reload` | The shared Claude OAuth grant (`claude.CredentialsPath`), or the operator's long-lived token in operator-token mode | Accepted: the host retains the shared Claude grant or operator token. |
| 3 | Device-flow login codes: `Credentials.SubmitLoginCode` (`runtime.go`), `POST /v1/agents/{name}/login-code` (`agent/login_code.go`) | Nothing itself, but each submitted code creates a long-lived login in the agent's HOME | Accepted: the resulting vendor login stays in the agent's HOME. |
| 4 | Omp agent sign-in homes: `Credentials.OmpAgentHomes` (`runtime.go`), `GET /v1/credentials/omp/homes` | Omp sign-ins stored in each agent's HOME | Accepted: the sign-ins stay in each agent's HOME. |
| 5 | Credential watchdog and supervisor probes: `Background.StartCredentialWatchdog` (`agent/credentials_watchdog.go`), `Supervisor.AgentHasValidCredential` / `AgentCredentialRefreshable` (`agent/authprobe.go`) | See the audit below | Accepted: the probes read host-held stores, and the watchdog handles the shared Claude grant. |

## Row 5 audit: do the watchdog and probes only observe?

#293 asks whether these only observe minted, short-lived state. They do
not. Verified at commit `c5dcdca7a61c` (`main`, 2026-12-22).

### The supervisor probes observe long-lived stores

`AgentHasValidCredential` and `AgentCredentialRefreshable` both call
`credentialFileProves` (`agent/authprobe.go`). It reads:

- **claude**: `claude.HasUsableToken` over the agent's credential paths.
  On purpose, this reports "usable" while a **refresh grant** is present,
  even after the access token has expired ("can a restart still use
  this?"). The refresh grant is the long-lived secret.
- **copilot**: the in-process `copilotAuthToken`, then the durable
  `copilotUserTokenProbePath`, then the agent's `~/.copilot/config.json`.
  These are all copies of the operator's device-flow user token.
- **codex**: `codexEnvHasCredentials` and the agent's codex auth file.
  This backend is not on #293's list. It is noted here so the ledger is
  complete.

The probes read the stores in rows 1 and 2 without writing, minting or
returning token material. They are accepted with those stores. If those
stores move to minted tokens, the probes will need to check whether the
host can mint a token for the agent.

### The watchdog holds and redeems the shared Claude grant

The file-presence probes (`copilotTokenUsable`, `claudeTokenUsable`) only
stat, open and parse files, as their contract says. But the same loop,
`StartCredentialWatchdog`, also drives three keepers, and they **write**
credentials. `refreshSharedClaudeCredential` runs on its own
`refreshTicker`. The other two share `bridgeTicker`, and they also run on
every tick of the main watchdog ticker:

1. `refreshSharedClaudeCredential` (`agent/claude_shared_refresh.go`,
   hivecommons/hive#18731). The runtime **redeems the shared Claude OAuth
   refresh grant itself** with `claude.RefreshTokens`, ahead of expiry,
   and writes the new grant atomically to the shared credentials file.
   This is the runtime holding and refreshing a long-lived secret. It is
   exactly what the "Converted" definition rules out. It is on by default.
   `HIVE_CLAUDE_SHARED_REFRESH=off` (any case) disables it, and so does
   every spelling `strconv.ParseBool` reads as false (`false`, `0`, `f`,
   `FALSE`); a true spelling (`true`, `1`) is accepted and leaves it on.
   Any other spelling of "disabled" — `no`, `disable`, a typo — is not
   accepted: the value is ignored with a WARN naming the variable and
   the rejected value, and the refresh stays on, so check the log after
   setting it mid-incident. The
   `HIVE_CLAUDE_SHARED_REFRESH_LEAD` and `HIVE_CLAUDE_SHARED_REFRESH_INTERVAL`
   tuning values hold the same contract: an invalid value keeps the default
   and WARNs once. Operator-token mode (`HIVE_CLAUDE_OAUTH_TOKEN`) skips it.
2. `RepairClaudeCredentialBridges` (`agent/claude_credential_bridge.go`).
   It moves a per-agent private copy of the grant back into the shared
   file. It never mints, prints or deletes a token, but it does handle the
   long-lived grant.
3. `syncUserSessionClaudeLogins` (`agent/usersession_login.go`). It copies
   a valid Claude login from a user session's HOME into the shared file.

The shared refresh exists for a correctness reason. Anthropic rotates the
refresh token on every use. When N CLIs share one grant and refresh it
concurrently, the server detects reuse and revokes the whole grant.
Having one refresher is what keeps a shared login alive. Moving that
refresh into the host does not remove the long-lived grant, it only
changes who holds it. If Hive later provides a mint for this login, it
can become the sole refresher and take over the handling that the
runtime's bridge and session-sync keepers perform today.
