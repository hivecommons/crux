# Platform support tiers

This is crux's policy for what "supported" means for an operating system: what
a tier promises, which CI lanes back the promise, and what platform-specific
code has to do. It is the operating-system counterpart of
[backend support tiers](backend-support-tiers.md), and exists so a platform bug
or PR can point at the criterion instead of restating the argument. Nothing
here changes runtime behavior.

It records option A of [#458](https://github.com/hivecommons/crux/issues/458):
macOS (darwin) is a tier-1 platform, alongside Linux.

## Platforms

| Platform | Tier | Shipped as | Tests run natively |
| --- | --- | --- | --- |
| `linux/amd64` | 1 | release archive, Homebrew, container image, `go install` | yes (Ubuntu runners) |
| `linux/arm64` | 1 | release archive, Homebrew, container image, `go install` | no, cross-compiled only |
| `darwin/arm64` | 1 | release archive, Homebrew, `go install` | yes (`macos-latest`) |
| `darwin/amd64` | 1 | release archive, Homebrew, `go install` | no, cross-compiled only |

Any other operating system is unsupported: it is not released and no lane
builds it.

## The tiers

**Tier 1, supported runtime.** A platform earns all of these:

1. A release archive covered by the signed checksums, and a Homebrew formula
   entry.
2. On every pull request, every push to `main` and the weekly scheduled run,
   on a native runner: `go build`, `go vet`, `go test -short -race` for every
   package including `./agent` (with behavioural tests failing closed), and the
   `crux serve` smoke.
3. The coverage floors and the test-skip baseline score the statements and
   skips only that platform compiles or runs.
4. Supervision features work there, or the platform difference is listed on
   this page.
5. Platform-specific code meets the [compatibility bar](#compatibility-bar).
6. A [silent supervision failure](#silent-supervision-failures) blocks the
   release.

**Build-only.** The module compiles for the platform, and binaries may be
published, with no promise that supervision works there. No platform is in this
tier today.

## What runs where

From [`ci.yml`](../.github/workflows/ci.yml),
[`nightly.yml`](../.github/workflows/nightly.yml) and
[`release.yml`](../.github/workflows/release.yml):

| Lane | Linux | darwin |
| --- | --- | --- |
| `build+vet+test` (every package but `./agent`) | yes | yes |
| `go test ./agent` | yes | yes |
| `smoke crux serve` | yes | yes |
| cross-compile, amd64 and arm64 | yes | yes |
| coverage floors and test-skip baseline | yes | yes (arm64), scored apart from Linux |
| golangci-lint, govulncheck, gosec | yes | no, so darwin-only files are not analysed |
| `lanes`/`api`/`serve` integration without `-short` | yes | no |
| nightly unshortened `./agent` | yes | no |
| libghostty backend (opt-in build tag, not in release binaries) | yes (amd64) | no |
| release pre-publish tests | yes | no, cross-compile only |

## Compatibility bar

**Shell.** Any shell that crux writes or runs on a tier-1 platform has to work
with what that platform ships:

- bash has to parse and run under macOS `/bin/bash` 3.2. Some of it is run with
  stderr discarded, where a parse error is invisible.
- `sh -c` scripts stay POSIX, and do not rely on GNU-only flags on a path that
  darwin reaches.
- A feature that needs a newer bash leaves the agent's command, output and exit
  status unchanged on an older one, and reports that it is inactive.
- A test of generated shell runs on the macOS lane, or checks the constructs by
  content so Linux catches them too
  (`TestRepeatFailureBashEnv_ParsesOnBash32`).

`.github/scripts/` is CI tooling that runs on Linux and is outside this bar;
`scripts/smoke.sh` runs on macOS and is inside it.

**Platform-specific Go.** Every Linux-only file has a counterpart that compiles
on darwin. A change that adds a build constraint, a `GOOS` check, or a read of
`/proc` or `/sys/fs/cgroup` says what happens on the other platform, and adds it
below when the answer is "less". A new check that cannot run on a platform says
so, instead of returning zero or an empty result.

| Linux | darwin | On darwin |
| --- | --- | --- |
| `agent/permissions_entry_linux.go` | `agent/permissions_entry_other.go` | Same repair, pinned through a write or parent-directory descriptor because there is no `O_PATH` |
| `agent/reap_scan_other.go` | `agent/reap_scan_darwin.go` | Same pre-relaunch reap of leftover CLI processes, matched on `HIVE_AGENT` through `sysctl` instead of `/proc`. A process whose environment darwin withholds (another user's when not root, or a code-signing restricted binary) is left alone |
| `agent/tmuxcompat/procname_linux.go`, `termios_linux.go` | `agent/tmuxcompat/procname_darwin.go`, `termios_darwin.go` | Same behavior |
| `egressmark/somark_linux.go` | `egressmark/somark_other.go` | No-op: `SO_MARK` and the iptables redirect it exempts from are Linux-only |
| `posture/check_linux.go` | `posture/check_other.go` | Reports no gaps without inspecting anything; an empty result is not evidence of containment |

## Known differences on darwin

### Linux only by design

These depend on Linux kernel or container features, or on a system component
newer than what darwin ships, and are not part of the tier-1 promise on darwin:

- Per-agent UID isolation, forced egress and the proxy's attribution of a
  connection to an agent by UID.
- Per-agent memory and CPU limits (cgroup v2). Crux logs a warning once.
- Attributing a crash to the OOM killer (cgroup counters). The crash itself is
  still detected.
- The libghostty session backend, which only Linux CI builds and tests.
- **The repeated-failure check's BASH_ENV route records only under bash 4 or
  newer** ([why](backend-support-tiers.md#repeated-failure-check)). Bash 4 or
  newer is a requirement of the check: the route shell is `/bin/bash`, which
  darwin ships as 3.2 and the script cannot arm its EXIT trap on
  ([#349](https://github.com/hivecommons/crux/issues/349)), so on a stock
  darwin host the rows for every covered backend the BASH_ENV route
  records — currently `claude`, `goose`, `codex`, `pi`, `opencode`, `kilo`,
  `gemini`, `aider` and the four inference backends that follow `claude` — read
  "repeat-failure check not available on this shell", and crux logs a
  warning once. The Covered rows in the
  [backend support tiers](backend-support-tiers.md#repeated-failure-check)
  table are the authority. `aider` sources the same recorder from
  `~/.bashrc` and runs it under `/bin/bash` too. Recording on bash 3.2, or
  preferring a newer bash on
  `PATH`, was dropped on 2026-12-29
  ([#501](https://github.com/hivecommons/crux/issues/501), keep/drop decision).

### Gaps

These are supervision behaviors that tier 1 covers and darwin does not deliver
yet. Each has a tracker with a keep/drop-by date
([#497](https://github.com/hivecommons/crux/issues/497)): the PR that closes one
removes it from this list, and a drop decision moves it to "Linux only by
design" above.

None listed today.

## Silent supervision failures

A silent supervision failure is a supervision feature (crash and stall
detection, restart and pause, session recycle, the repeated-failure check,
permission repair) that does not work on a tier-1 platform while nothing says
so. Once found, it blocks the next release until it is fixed, or until crux
reports the feature unavailable at run time and this page lists the difference.

The gaps listed above predate this rule and do not block a release on their
own.

`release.yml` tests on Linux only, so whoever cuts a release checks before
tagging that the macOS lanes are green on the commit being tagged.

## Changing a platform's tier

A platform moves to tier 1 with a PR that adds its lanes and packaging and
updates this page. Demotion is one PR that updates this page and the README
install section, and drops the platform from `.goreleaser.yaml` and the
Homebrew formula if it is no longer published.
