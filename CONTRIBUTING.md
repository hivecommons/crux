# Contributing to Crux

Crux, the agent runtime inside [Hive](https://github.com/hivecommons/hive),
is developed in this repository; code, issues and pull requests are
preferred here. (Until 2026-12-14 this repository was a published copy of
Hive's `src/crux`; the mirror was retired in
[hivecommons/hive#23890](https://github.com/hivecommons/hive/pull/23890).
Hive's `v6` branch still carries an in-tree copy — see "Hive v6's in-tree
copy" below.)

## Finding something to work on

- Browse [`good first issue`](https://github.com/hivecommons/crux/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22) for small, well-scoped tasks, or [`help wanted`](https://github.com/hivecommons/crux/issues?q=is%3Aissue+is%3Aopen+label%3A%22help+wanted%22) for work maintainers would welcome help with.
- Ask setup and contributor questions on [Discord](https://hivecommons.dev/discord).
- Meet the maintainers at the biweekly [Hive Commons community meeting](https://docs.hivecommons.dev/docs/community/meetings).

## Hive v6's in-tree copy

Hive's `v6` branch still carries a copy of this module at `src/crux`. An
option-B freeze of that copy — v6 pull requests that touch `src/crux`
redirected to this repository rather than merged, back-ports only by
recorded exception — was decided on 2026-12-23
([#255](https://github.com/hivecommons/crux/issues/255)), and reversed the
next day by the owner's update there: the hive pull request that would
have enacted it
([hivecommons/hive#26580](https://github.com/hivecommons/hive/pull/26580))
closed without merging, changes to v6's in-tree copy stay allowed, and
developing Crux in this repository first is preferred but not enforced —
nothing redirects a Hive v6 pull request that touches `src/crux` (Hive's
crux port reminder on v6 is advisory). Hive `v7` consumes this module
directly (`github.com/hivecommons/crux` pinned in its `src/go.mod`), so a
change landed here reaches v7 through the usual pin bump, with no port
step.

Back-porting a change into v6's in-tree `src/crux` still happens when v6
itself needs a fix before its release line moves to the external module.
The list below records each one — it began as the reversed freeze's
exception ledger and is kept as the record of v6 back-ports: add a line
in a crux pull request opened alongside (and merged before) the v6
back-port, naming the v6 pull request, the crux change it back-ports,
and why v6 needs it; the v6 back-port pull request names its entry.

Recorded v6 back-ports:

- <!-- each entry: hivecommons/hive#<n> back-ports crux PR #<m> — why v6 needs it, recorded YYYY-MM-DD -->
- hivecommons/hive#27013 back-ports the sandbox read relay GraphQL fix for #356 (branch `sec/fix-graphql-envelope`) — v6's in-tree `src/crux` copy carries the same bypass, where a scoped sandbox Job could read private repositories outside its scope through GraphQL, and v6 needs the fix before its release line moves to the external module; approved by the maintainer decision on #356 (option A), recorded 2026-12-25 under the #255 freeze this section has since recorded as reversed.

## Making a change

1. Open an issue first for anything larger than a small fix, so the approach
   can be agreed before code is written.
2. Branch from `main`, keep the change to one concern, and add or update
   tests for the behaviour you change.
3. Sign off every commit (`git commit -s`); the DCO check refuses unsigned
   commits. Commit messages must not credit an AI tool (for example a
   co-author line naming one); the ai-credit check refuses them.
4. Start the PR title with an emoji: ✨ feature, 🐛 fix, 📖 docs, 🌱 chore,
   ⚠️ breaking. Say why the change is needed and how you checked it, and
   link the issue (`Fixes #n` or `Refs #n`).
5. CI is the gate: build, vet, `go test -short -race`, the per-package
   coverage floors in `.github/scripts/coverage-floors.sh`, the per-function
   coverage floors in `.github/scripts/coverage-function-floors.sh` (a
   function the scored suites leave below 75% — untested error branches
   hiding inside a passing package's residue, crux#587 — needs an entry in
   `.github/function-coverage-baseline.txt` naming its measured figure and
   a tracking issue; fix the residue rather than baselining it whenever you
   can), the test-skip
   accounting in `.github/scripts/check-test-skips.sh` (a test that skips
   in a lane needs a justified entry in
   `.github/test-skip-baseline.txt`, or in
   `.github/test-skip-baseline-darwin.txt` if it skips only on macOS — fix the
   skip rather than baselining it; both gates score the macOS logs apart from
   the Linux ones), the conditional-build accounting in
   `.github/scripts/check-conditional-builds.sh` (a non-test `.go` file that
   no scored build compiles needs a justified entry in
   `.github/conditional-build-baseline.txt`),
   golangci-lint, govulncheck, the gosec ratchet
   (`.github/scripts/check-gosec-ratchet.sh` fails on any gosec finding
   `.github/gosec-baseline.txt` does not carry — fix a finding rather than
   baselining it; the frozen backlog is burned down in
   [#662](https://github.com/hivecommons/crux/issues/662)), action-pin
   resolution, exact version
   pins on the tools the installer actions download
   (`.github/scripts/check-tool-version-pins.sh`, #571), the Go
   file-size ratchet in `.github/go-file-size-ratchet.txt` (split a file
   rather than raising its entry), the mechanism genericity gates in
   `.github/scripts/check-neutral-vocabulary.sh` and
   `.github/scripts/check-mechanism-deps.sh`, the mechanism API ratchet in
   `.github/scripts/check-mechanism-api.sh` (see "The mechanism contract"
   below), shellcheck over the bash gate scripts (`.github/scripts/*.sh`,
   `scripts/smoke.sh`, `forgejwt/testdata/forgejo-live.sh`,
   `sandbox/substrateapi/generate.sh` and every repeat-failure harness
   script matched by `agent/testdata/repeat_failure/*/*.sh` (a glob, so a new
   harness's script is linted without editing a list; `make lint-scripts`
   runs it locally) and a
   `crux serve` smoke. The `go test` run also carries the README
   reference-drift checks (`readme_reference_test.go`): the factual tables
   README.md states — the `crux.Runtime` role table, the Commands table,
   the backend list, the `crux serve` flags, the repository paths it
   names — are re-derived from the code, so adding a method, verb,
   backend, serve flag or renaming a path goes red until the README
   follows (#285). `agent_definitions_reference_test.go` does the same for
   the YAML keys of `config.AgentConfig` in `docs/agent-definitions.md`
   (#415). The mirror gate
   (`internal/testutil/mirror_gate_test.go`, #692) fails on any comment in
   non-test source claiming a declaration is kept in sync with, or mirrors,
   another (`kept in sync`, `mirrors pkg.Name`, ...) unless its `mirrorSites`
   entry names the test that asserts the sync, or says why none can
   (`outside:` another repository, `not a copy:`): use the canonical
   declaration instead of a copy wherever an import path allows it.

The module stays standalone: it must never import
`github.com/hivecommons/hive`. Host-specific behaviour belongs behind the
interfaces a host wires (see "What crux exposes" in the README).

Linux and macOS are both tier-1 platforms. Shell that crux runs has to work
under macOS `/bin/bash` 3.2, and platform-specific code has to say what happens
on the other platform: see
[docs/platform-support-tiers.md](docs/platform-support-tiers.md).

## The mechanism contract

`effectledger`, `audit`, `gate` and the `Profile` types in
`sandbox/profile.go` are Crux's domain-neutral mechanisms
(runbooks/ROADMAP.md, "Genericity rules as enforceable policy"). Two CI
gates keep them neutral:

- **Vocabulary** (`.github/scripts/check-neutral-vocabulary.sh`): the
  non-test source of the mechanism packages, `sandbox/profile.go` and
  `examples/effectdemo` contains none of the words `kick`, `clank`, `acmm`,
  `lane`, `stage`, `spoke`, `hive` — matched case-insensitively as
  substrings, so compounds like `HiveConfig` fail too. Comment lines and
  lines naming this module's own import path are exempt.
- **Dependencies** (`.github/scripts/check-mechanism-deps.sh`):
  `effectledger`, `audit` and `gate` depend only on the Go standard library
  (and this module); `examples/effectdemo` additionally imports only the
  mechanism packages (the sandbox Profile types ride on the host runtime
  package, so that import carries the package's baggage with it — the gate
  confines the example's own imports, not what a mechanism transitively
  brings); the import block of `sandbox/profile.go` is standard
  library only.

Their public contract is additive only within a minor release: new fields,
new concrete methods, new optional interfaces and new packages may be
added, but no exported symbol is removed or changed in place, and no method
is added to an existing exported interface — ship new capabilities as a
separate optional interface callers type-assert. A deprecated symbol keeps
its `// Deprecated:` comment (naming its replacement) for at least two
minor releases and 90 days, whichever is longer, and is removed only in a
major release with every removal listed in the release notes.

The compatibility half of this contract is CI-enforced (crux#251):
`.github/scripts/check-mechanism-api.sh` renders the exported surface of
`effectledger`, `audit`, `gate` and `sandbox/profile.go` with `go doc`,
compares it with the last tagged release, and fails the pull request when
a released line is removed or changed, or when an addition is not recorded
under "Unreleased" in `runbooks/API-CHANGELOG.md`. A breaking change
before a major release additionally needs a maintainer decision on an
issue. What v1.0 requires of these packages is defined in
`runbooks/ROADMAP.md` ("The stability bar"). The deprecation window and the rule against adding a method to an existing
exported interface remain review-enforced: the gate sees such a method as
an ordinary addition.

## Ports from Hive v6

The Hive v7 sync copies commits that change v6's `src/crux` into this
repository, each with a `Hive-Commit: <full v6 sha>` line. When some of them
do not apply, it opens a partial port pull request that names them. The sync
looks for missing commits on every run, also when v7 builds
(hivecommons/hive#28433), and its run fails for as long as one of them needs a
person.

Before a partial port pull request merges, every commit it names as not
applied is either:

- ported in that pull request, or
- tracked by an issue here titled `port: v6 <short sha> <subject>`, with the
  full v6 SHA and a link to the port pull request. Whoever merges the pull
  request opens the issue if nobody has.

Close such an issue only with a commit on `main` that carries
`Hive-Commit: <full v6 sha>`, the line the sync reads to stop retrying. A
hand port carries it. If nothing in the v6 commit applies here (for example
it only edits a test this repository dropped), or its change is already here
without the line, the closing commit still carries the line and says why.

The drift report (`v6-drift.yml`, daily) is the other half of the
arrangement's soundness (crux#459): it compares this repository with v6's
in-tree `src/crux` at the content level, through the same path and module
rewrites the sync's ports apply, and keeps every divergent path as a row in
one open issue (`[drift] crux main vs Hive v6 src/crux`) whose body it
replaces each run. A `v6-ahead` row is an un-ported v6 change — the rule
above applies to it; a `crux-ahead` row needs nothing, this repository is
the source of truth. The report's one red condition is a `crux-ahead` row
that later converges while its v6 commit stood still: the shape of a port
silently replacing a change made here (the #357 class), so check those
before closing them. A deliberate hand port that takes v6's side of a file
can trip it; the row asks for a look, not for a revert.

A `v6-ahead` row can also name a change the commit-level sync can never
list: the sync's window is `--no-merges`, so a v6 change that landed only
through a merge commit (a v5 -> v6 forward-merge's hand resolution) reaches
the record through this report alone. Such a row closes the same way —
port it, or put a commit on `main` carrying its `Hive-Commit:` line that
says why nothing ports.

## Releases

Before tagging, do the two steps the v1.0 stability bar counts on
(runbooks/ROADMAP.md, "The stability bar"); a release does not ship
without both (crux#438):

1. Rename the "Unreleased" section of `runbooks/API-CHANGELOG.md` to the
   coming tag and start a fresh, empty "Unreleased" section. Every minor
   release gets a section, including one that changed no mechanism
   surface — record that as "No mechanism surface changed in this
   release" — so the bar's criterion 4 ("every minor release since the
   changelog started lists its mechanism API additions") stays checkable
   in the file rather than remembered. The release notes embed that file,
   so the mechanism API record ships with the release.
2. Evaluate the v1.0 bar and record the outcome in that release's
   changelog section: met or not, which criterion is outstanding, and
   which minor release the evaluation moves to. An evaluation that
   happened but was not recorded is a missed release step, not a
   deferred one.

Also check, before tagging, that the macOS legs are green on the commit being
tagged (the release workflow tests on Linux only) and that no
[silent supervision failure](docs/platform-support-tiers.md#silent-supervision-failures)
is open against a tier-1 platform.

A release is the consumer vehicle for the install paths the README front
door serves — Homebrew, `go install`, the container image and the release
archives — not the channel Hive develops against: Hive pins crux by
pseudo-version on `main` and moves when it chooses ([#256](https://github.com/hivecommons/crux/issues/256), decision
taken by Hive: option A, a release is a consumer checkpoint). The policy:

- **Cadence.** Cut a release every two weeks whenever anything merged
  since the last tag is reachable from the `crux` CLI, the `crux serve`
  HTTP API or the Go API. If nothing user-visible has merged, skip that
  cycle. Cut sooner when a fix users are hitting has merged; do not hold
  it for the cadence.
- **Contents.** A release is a plain checkpoint of `main`: no release
  branches, no cherry-picks — whatever merged ships. Merged work that is
  not yet the default path (for example the libghostty-vt session backend
  behind its build tag) may ride along; say so in the release body when
  it does.
- **Compatibility.** Tags carry the mechanism contract above for
  `effectledger`, `audit`, `gate` and the sandbox profiles: additive
  within a minor, removals only in a major. The rest of the module is
  pre-1.0 and carries no compatibility promise: a v0.x minor may change
  exported Go APIs, CLI flags or `crux serve` responses. Breaking PRs are
  titled ⚠️; anyone who needs stability should pin an exact tag rather
  than ride `@latest`.

To cut one: push a signed `vX.Y.Z` tag on `main`, then bump the README's
`Current release:` line and the release versions its install commands and
the integration guide pin to the new tag — the README reference test
refuses a current-release claim for a version no tag carries, so the bump
follows the tag and never precedes it. `release.yml` builds the
archives, the cosign-signed checksums and the `ghcr.io/hivecommons/crux`
image, with release notes that carry the mechanism API record. Then bump
`Formula/crux.rb` in hivecommons/homebrew-hive, and — when Hive wants to
consume a specific tag instead of `main` — open a PR in Hive that runs
`go get github.com/hivecommons/crux@vX.Y.Z && go mod tidy` in `src/`.

## Security

Do not file vulnerabilities as public issues. Follow Hive's
[SECURITY.md](https://github.com/hivecommons/hive/blob/v6/SECURITY.md).
