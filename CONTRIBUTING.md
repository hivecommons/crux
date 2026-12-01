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
   entry) and a `crux serve` smoke.

The module stays standalone: it must never import
`github.com/hivecommons/hive`. Host-specific behaviour belongs behind the
interfaces a host wires (see "What crux exposes" in the README).

## Releases

Push a signed `vX.Y.Z` tag on `main`. `release.yml` builds the archives,
the cosign-signed checksums and the `ghcr.io/hivecommons/crux` image. Then
bump `Formula/crux.rb` in hivecommons/homebrew-hive, and open a PR in Hive
that runs `go get github.com/hivecommons/crux@vX.Y.Z && go mod tidy` in
`src/`.

## Security

Do not file vulnerabilities as public issues. Follow Hive's
[SECURITY.md](https://github.com/hivecommons/hive/blob/v5/SECURITY.md).
