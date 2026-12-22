# Contributing to Crux

Crux, the agent runtime inside [Hive](https://github.com/hivecommons/hive),
is developed in this repository. Code, issues and pull requests all belong
here. (Until 2026-12-14 this repository was a published copy of Hive's
`src/crux`; the mirror was retired in
[hivecommons/hive#23890](https://github.com/hivecommons/hive/pull/23890).)

## Making a change

1. Open an issue first for anything larger than a small fix, so the approach
   can be agreed before code is written.
2. Branch from `main`, keep the change to one concern, and add or update
   tests for the behaviour you change.
3. Sign off every commit (`git commit -s`); the DCO check refuses unsigned
   commits.
4. Start the PR title with an emoji: ✨ feature, 🐛 fix, 📖 docs, 🌱 chore,
   ⚠️ breaking. Say why the change is needed and how you checked it, and
   link the issue (`Fixes #n` or `Refs #n`).
5. CI is the gate: build, vet, `go test -short -race`, the per-package
   coverage floors in `.github/scripts/coverage-floors.sh`, golangci-lint,
   govulncheck, gosec, action-pin resolution, the Go file-size ratchet in
   `.github/go-file-size-ratchet.txt` (split a file rather than raising its
   entry), the mechanism genericity gates in
   `.github/scripts/check-neutral-vocabulary.sh` and
   `.github/scripts/check-mechanism-deps.sh` (see "The mechanism contract"
   below), shellcheck over the bash gate scripts (`.github/scripts/*.sh`
   and `scripts/smoke.sh`; `make lint-scripts` runs it locally) and a
   `crux serve` smoke.

The module stays standalone: it must never import
`github.com/hivecommons/hive`. Host-specific behaviour belongs behind the
interfaces a host wires (see "What crux exposes" in the README).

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
major release with every removal listed in the release notes. This part of
the contract is enforced in review, not by CI.

## Releases

Push a signed `vX.Y.Z` tag on `main`. `release.yml` builds the archives,
the cosign-signed checksums and the `ghcr.io/hivecommons/crux` image. Then
bump `Formula/crux.rb` in hivecommons/homebrew-hive, and open a PR in Hive
that runs `go get github.com/hivecommons/crux@vX.Y.Z && go mod tidy` in
`src/`.

## Security

Do not file vulnerabilities as public issues. Follow Hive's
[SECURITY.md](https://github.com/hivecommons/hive/blob/v5/SECURITY.md).
