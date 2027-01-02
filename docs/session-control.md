# Session control socket

How a program other than the one that spawned a session drives it. A tmux
session has the tmux client for this; a libghostty session is a PTY inside one
process, so that process serves a socket instead.
[pluk](https://github.com/hivecommons/pluk) uses it for `attach`, `open`,
`send`, `sessions` and `watch --capture`. The protocol is a compatibility
surface: operations and fields may be added, but existing ones are not
removed or reinterpreted. pluk's half of the contract, and the checks that
keep it honest, are
[pluk's `docs/control-protocol.md`](https://github.com/hivecommons/pluk/blob/main/docs/control-protocol.md);
this page is the host's half.

## Starting a session

From a shell, one process per session:

```bash
go build -tags libghostty -o ~/bin/crux-session ./cmd/crux-session
pluk attach my-agent --cli=claude --backend=libghostty
```

The build needs libghostty-vt installed where `pkg-config` finds it (see
[libghostty-pilot.md](libghostty-pilot.md)). pluk runs
`crux-session --detach --name=... --dir=... --run-dir=... --backend=...`. The
host is its own session leader, so the terminal that started it can close.
It exits when the session's command does.

From Go, in the calling process:

```go
backend, err := sessionbackend.New("libghostty")
session, err := sessionbackend.SpawnPluk(backend,
	sessionbackend.SpawnOptions{ID: "scanner", Argv: []string{"claude"}},
	sessionbackend.PlukOptions{CLI: "claude"})
```

That session ends with the process. `SpawnPluk` also pipes the output through
`pluk watch` from the first byte. `SpawnControlled` only adds the socket.

`SpawnPluk` writes the session's events to `<run dir>/logs/<name>.jsonl`. The
logs directory is deliberately not held to the sessions directory's rule —
hive shares one between several agent uids — so only the log file itself is
protected: it is opened without following a symlink, mode 0600. Layouts where
one user owns the whole run dir can pass `PlukOptions.PrivateLogsDir` to opt
into the sessions directory's check for the logs directory too, refusing a
directory that user does not control (crux#724).

## The socket

`<run dir>/sessions/<name>.sock`, where the run dir is pluk's: `--run-dir`,
else `$PLUK_RUN_DIR`, else `$XDG_RUNTIME_DIR/pluk`, else `<tmpdir>/pluk-<uid>`.
Names are letters, digits, `_` and `-`. The operating system limits the whole
path to about 100 bytes.

The directory is mode 0700 and must belong to the serving user, and so must
the path it sits on: every directory above it, up to the root, must belong to
the serving user or to root, and none of them may be writable by others
unless the sticky bit pins entries to their owners, as `/tmp` does. A leaf the
user owns can still sit inside a directory someone else controls — planted as
a symlink, or left writable to others — and from there the socket can be
swapped for a fake server; refusing to serve on such a path closes that
(crux#724). A symlink on the path is held to the same rule twice over
(crux#725): the link itself must belong to the serving user or root — its
owner is the one who can retarget it — and the chain it resolves to is
checked too, one hop at a time: every directory an intermediate link passes
through is examined, not only the final target's own path. So a run dir
symlinked out of a sticky `/tmp` into territory someone else rearranges is
refused even though the link lands on a directory the serving user owns, and
so is a chain routed through a link that sits in such territory. The socket
is 0600. Anyone who can connect can type into the session and, with `pipe`,
run commands as its user, so there is no weaker access level. A socket that
refuses connections was left by a killed host, and the next session of that
name replaces it. A live one makes a second session of the same name fail.

## Requests

One connection carries one request: a JSON object on one line (at most 8 MiB),
answered by one JSON line.

| `op` | Fields | Effect |
| --- | --- | --- |
| `info` | | Nothing; the reply describes the session |
| `type` | `text` | Types the text exactly, without Enter |
| `keys` | `keys` | Presses keys by tmux name (`Enter`, `C-c`, `Up`); an unknown name is typed as text |
| `capture` | `scrollback` | `text` is the visible screen, or with `scrollback` the history too, with wrapped lines joined |
| `pipe` | `command` | Sends output from now on to a shell command's stdin, replacing the previous one; `""` stops |
| `attach` | `cols`, `rows` | Connects a terminal, see below |

### Reply fields

```json
{"ok":true,"id":"scanner","backend":"libghostty","exited":false,"piped":true}
```

A failure is `"ok":false` with `error`. `text` is present when there is any.

| Field | Present | Meaning |
| --- | --- | --- |
| `ok` | always | `false` means the request failed |
| `error` | on failure | why it failed |
| `id` | always | the session name |
| `backend` | always | what runs the terminal |
| `exited` | always | `true` once the session's command has ended |
| `piped` | always | whether a `pipe` command is open now |
| `text` | when there is any | the `capture` result |

### attach

After the reply line the server sends terminal output that paints the current
screen and then keeps it current. The client sends `type` and `resize`
(`cols`, `rows`) lines, which get no reply. Closing the connection detaches.
All clients of a session share one size, the latest one set.

The output is drawn from the terminal's state. It is not the program's own
bytes, so a query the program sends is answered once, by the session, however
many terminals are connected.

The tmux backend refuses `attach`: use `tmux attach`.

## Observability

The host records its lifecycle and the control surface's failures on stderr
through `log/slog` (crux#441): session start (name, backend), session exit,
the host stopping on a signal, the control socket stopping, persistent accept
failures (one record per 10 seconds per cause — the serving loop keeps
retrying every 50ms), requests that cannot be read and replies that never
reach the client. The records filter at `CRUX_LOG_LEVEL` exactly like the
`crux` binary's do (`warn` by default, so the Info-level lifecycle records
stay off until the level is raised; the warnings — a wedged accept loop, a
client whose operation failed — always show). From Go,
`WithControlLogger` directs the same records to the host's own logger; a
socket served without one records nothing, as before.

Requests and accept failures are also counted on the OpenTelemetry meter
(`crux.session.control.requests` by op, `crux.session.control.accept.errors`).
The host registers the OTel SDK's meter provider — and bridges these records
onto the logs pipeline — when `OTEL_EXPORTER_OTLP_*` names an endpoint, the
same env-driven decision the `crux` binary makes; without one the counters
are zero-cost no-ops and the records stay on stderr.
