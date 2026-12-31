# Dashboard user sessions: uids, groups and directories

A dashboard user session is a person's own terminal, not an agent lane. The
runtime runs each one under a dedicated uid with one shared group, and gives it
its own home, work and tmp directories on the persistent volume. This page is
the contract a host has to meet before sessions can start. Everything here is
read from the environment of the hive process; no setting goes in
`hive.yaml`.

The runtime checks the uid and gid settings every time a session starts, and
refuses to start the session if they could collide with another identity
(`userSessionUID` and `checkUserSessionGID` in
[`agent/usersession_priv.go`](../agent/usersession_priv.go)). A host set up
without the range and groups below does not run sessions in a weak setup: they
fail to start, with one of the errors listed further down.

## Identities

| Variable | Default | Constraint |
|---|---|---|
| `HIVE_SESSION_UID_BASE` | `20001` | First uid of the reserved session range. Must be at least `10000`, and above `HIVE_UID_BASE`, the agent uid base (default `2001`, allocated upward). |
| `HIVE_SESSION_UID_SLOTS` | `8192` | Number of session slots. A session in slot *n* (1-based, given by the dashboard store) runs as `HIVE_SESSION_UID_BASE + n - 1`. The range is `base .. base + slots - 1`. |
| `HIVE_SESSIONS_GID` | `20000` | The only group every session uid runs with. It lets sessions share the per-hive workspace checkout through group write. It needs no `/etc/group` entry. It must not be inside the session uid range, must not be the reader group, and must not be the hive process's own gid or any group the hive process belongs to (for example `node` or `hive-launch`). |
| `HIVE_SESSIONS_READER_GID` | gid of group `hive-launch` | The group that may **read** session sandboxes, so the hive can read transcripts to resume a session. When unset, the group `hive-launch` must exist. If it does not, sessions do not start; there is no fallback to a broader group. Agents and sessions are not members. |
| `HIVE_SESSIONS_ATTACH_GID` | the hive process's gid | The group a session's tmux socket directory is opened to (mode `0710`), so the terminal attacher (ttyd, running as the hive's own uid and groups) can find the socket. Set it only if the attacher runs with a different group. |

Non-numeric or non-positive values of `HIVE_SESSION_UID_BASE`,
`HIVE_SESSION_UID_SLOTS`, `HIVE_SESSIONS_GID` and `HIVE_SESSIONS_ATTACH_GID`
are ignored and the default is used. A bad `HIVE_SESSIONS_READER_GID` is an
error.

For each start the runtime also refuses a session uid that is `0`, or the
proxy's uid (`1001`). It also refuses to start if any agent in the uid map
(`/var/run/hive/uid-map.json` or the persisted `/data/.hive/uid-map.json`) has
a uid inside the session range. Moving the agent base or the session base so
that the ranges overlap therefore stops sessions rather than sharing a uid.

The session uid is in neither `node` (every agent's group) nor `hive-launch`.
So it cannot read `/secrets/*.pem`, `/data/secrets`, `/data/.hive` or the
hive's `/proc/<pid>/environ`, and it cannot exec the `su-exec` helper
(`root:hive-launch`, mode `4750`). The hive switches to the session uid
through that helper, the same way it reaches an agent's uid, so `su-exec` must
be installed with that owner and mode, and the hive must be in `hive-launch`.

## Directories

| Variable | Default | What lives there |
|---|---|---|
| `HIVE_SESSIONS_DIR` | `/data/sessions` | The sessions data root, shared with the dashboard store: `sessions.json`, the per-session workspace state (`worktree-init/<id>`), and the per-session directories older releases created, which the runtime cleans up. |
| `HIVE_SESSIONS_SANDBOX_DIR` | `/data/session-sandbox` | One directory per session, named by its id. The root is mode `0711`, so a session uid can reach its own directory but cannot list the others. |
| `HIVE_SESSIONS_WORKSPACE_DIR` | `<HIVE_SESSIONS_SANDBOX_DIR>/workspace` | The shared per-hive repository checkout sessions work in, group-writable for `HIVE_SESSIONS_GID`. The root and the `<org>` directories under it are hive-owned and mode `0711`. |

Each session's sandbox directory is `root:<reader gid>`, mode `0751`, and
holds three children, `home`, `work` and `tmp`, each owned
`<session uid>:<reader gid>` with mode `2750`. The session can write only its
own children. The hive can read them through the reader group. No other
session, and no agent, can read them.

All three roots belong on the persistent volume: a session's home holds its
copied CLI logins and its transcripts, and the workspace holds the clone.

## Environment of a session

A session does not inherit the hive's environment. It gets a fixed allowlist
(`PATH`, locale, `TZ`, `TMUX_TMPDIR`, CA bundle variables, and the proxy
variables when their value carries no credentials) and `TERM=xterm-256color`.

| Variable | Default | Constraint |
|---|---|---|
| `HIVE_SESSIONS_ENV_PASSTHROUGH` | empty | Comma-separated extra variable names copied from the hive process into sessions, for example a vendor API key. Names that are, or look like, a hive, dashboard, hub, terminal or GitHub credential are always refused: anything starting `HIVE_`, `GITHUB_` or `GH_`, anything containing `GITHUB_TOKEN`, and the hive's known credential variables ([`agent/usersession_env.go`](../agent/usersession_env.go)). |

## Provisioning checklist

1. Leave the uids from `HIVE_SESSION_UID_BASE` to
   `HIVE_SESSION_UID_BASE + HIVE_SESSION_UID_SLOTS - 1` (by default
   20001 to 28192) free for sessions. Keep `HIVE_UID_BASE` and the agents it
   allocates below that range.
2. Make sure the group `hive-launch` exists, that the hive process is a member
   and that no agent is, or set `HIVE_SESSIONS_READER_GID`.
3. Pick a `HIVE_SESSIONS_GID` (default 20000) that is not a group the hive
   process belongs to, not the reader group and not inside the session uid
   range.
4. Install `su-exec` as `root:hive-launch`, mode `4750`.
5. Put `HIVE_SESSIONS_DIR` and `HIVE_SESSIONS_SANDBOX_DIR` (and
   `HIVE_SESSIONS_WORKSPACE_DIR` if you move it) on the persistent volume.

## Errors a misprovisioned host shows

| Error | Fix |
|---|---|
| `HIVE_SESSION_UID_BASE=<n> is below 10000, inside the range agent uids are allocated from` | Raise the base to at least 10000. |
| `HIVE_SESSION_UID_BASE=<n> must be above HIVE_UID_BASE` | Raise the session base, or lower the agent base. |
| `agent "<name>" uses uid <n> inside the reserved session range ...` | Move the session range above the agents' uids. |
| `session uid slot <n> is outside 1..<slots>` | Raise `HIVE_SESSION_UID_SLOTS`, or end sessions. |
| `HIVE_SESSIONS_GID=<n> is inside the reserved session uid range ...` / `is the sandbox reader group ...` / `is the hive's own group` / `is a group the hive belongs to` | Pick another sessions gid (step 3). |
| `per-session isolation needs the "hive-launch" group or HIVE_SESSIONS_READER_GID` | Create the group, or set the variable (step 2). |
| `HIVE_SESSIONS_READER_GID must be a positive integer` | Fix the value. |
