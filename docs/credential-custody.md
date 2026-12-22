# Credential custody ledger

This is the in-tree record behind the README's credential bullet and its
tracking epic, [#293](https://github.com/hivecommons/crux/issues/293).
The goal: Crux never holds a long-lived secret that the host owns. It asks
the host for short-lived, scoped tokens instead. Each host-held path ends
up in one of two states:

- **Converted**: the runtime asks the host through the callback seam and
  never holds or refreshes the long-lived secret itself.
- **Accepted**: the path stays host-held on purpose, and this page records
  why.

A path that is neither stays **Open**. A disposition changes only when a
maintainer agrees to it, on #293 or by merging the PR that records it.
When no path is Open, rewrite the README bullet to say the goal is met.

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

Nothing in the seam can mint an Anthropic OAuth access token or a Copilot
session token. So no Claude or Copilot path below can be converted by a
change in this repository alone. Converting one needs a new optional host capability
(for example a `credentials` mint that the host backs with its own vendor
login), and that capability has to be designed together with Hive.

## Ledger

| # | Path | What it holds | Status |
|---|------|---------------|--------|
| 1 | Copilot token store: `Credentials.CopilotToken` / `CopilotTokenSource` / `SetCopilotToken` / `ActivateCopilotToken` (`runtime.go`), `PUT /v1/credentials/copilot`, `Background.StartCopilotSessionRefresh` (`agent/manager_tokens.go`) | The operator's Copilot device-flow user token, kept in process and in the durable file `CopilotUserTokenPath` | Open: no seam can mint it (see above) |
| 2 | Claude credential store: `Credentials.ReloadClaudeToken` / `ClaudeCredentialCandidatePaths` (`runtime.go`), `GET /v1/credentials/claude`, `POST /v1/credentials/claude/reload` | The shared Claude OAuth grant (`claude.CredentialsPath`), or the operator's long-lived token in operator-token mode | Open: no seam can mint it |
| 3 | Device-flow login codes: `Credentials.SubmitLoginCode` (`runtime.go`), `POST /v1/agents/{name}/login-code` (`agent/login_code.go`) | Nothing itself, but each submitted code creates a long-lived login in the agent's HOME | Open: follows rows 1, 2 and 4 |
| 4 | Omp agent sign-in homes: `Credentials.OmpAgentHomes` (`runtime.go`), `GET /v1/credentials/omp/homes` | Omp sign-ins stored in each agent's HOME | Open |
| 5 | Credential watchdog and supervisor probes: `Background.StartCredentialWatchdog` (`agent/credentials_watchdog.go`), `Supervisor.AgentHasValidCredential` / `AgentCredentialRefreshable` (`agent/authprobe.go`) | See the audit below | Open: audited. The probes follow rows 1 and 2. The watchdog's shared Claude refresh is a long-lived-secret holder of its own. |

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

The probes never write, mint or return token material. They read the
stores in rows 1 and 2, so they can be converted only when those rows
are. If rows 1 and 2 are converted, the probes need a new question: "can
the host mint for this agent?" instead of "is there a usable file?".
Until then they carry no custody risk of their own.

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
   `HIVE_CLAUDE_SHARED_REFRESH=off` disables it. Operator-token mode
   (`HIVE_CLAUDE_OAUTH_TOKEN`) skips it.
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
changes who holds it. And the seam cannot mint the result, as explained
above.

### What it would take to close row 5

Two possible dispositions. Choosing between them is the maintainers'
call:

- **Accept**: record that the shared Claude grant (and the keepers that
  look after it) stays runtime-held for as long as Claude agents run on a
  shared OAuth login, because the vendor offers no scoped, short-lived
  token the host could mint. The probes are accepted along with rows 1
  and 2.
- **Convert**: add an optional host capability that returns a
  short-lived Claude access token per request. The host then becomes the
  one refresher (it moves `refreshSharedClaudeCredential` out of the
  runtime), and the bridge and session-sync keepers are deleted. This is
  cross-repository work in Hive and the callback contract.
