# Mechanism API changelog

Every change to the exported surface of the four mechanism packages
(`effectledger`, `audit`, `gate`, and the `Profile` types in
`sandbox/profile.go`) is recorded here, in the release that shipped it.
CI enforces the record (`.github/scripts/check-mechanism-api.sh`,
crux#251): a pull request whose diff adds or removes surface lines fails
until each one has an entry in an accepted section below — "Unreleased",
or the section of a release newer than the last tag.

Entry format: one line per API line, naming the surface and carrying the
declaration in backticks, for example:

- `gate`: `func New(hooks ...Hook) *Pipeline`

A line that removes or changes a released symbol is a breaking change
(runbooks/ROADMAP.md, "The stability bar"): it needs a maintainer decision
on an issue, and an entry marked `(breaking)`.

When a release is cut, its "Unreleased" section is renamed to the tag and
a fresh, empty "Unreleased" section takes its place; the release notes
embed this file, so the record ships with the release. Every minor
release gets a section, including one that changed no mechanism surface
(record that as "No mechanism surface changed in this release"), and each
release's section carries that release's v1.0 stability-bar evaluation
outcome (runbooks/ROADMAP.md, "The v1.0 bar"). Both are required steps of
the release procedure (CONTRIBUTING.md, "Releases"): a release does not
ship without its changelog section and the evaluation recorded in it
(crux#438).

## Unreleased

- None yet.

## v0.7.0

No mechanism surface changed in this release: the exported surface of
`effectledger`, `audit`, `gate` and `sandbox/profile.go` at v0.7.0 is
identical to v0.6.0, and to v0.5.0 where the record started.

v1.0 stability-bar evaluation at v0.7.0: not met. No second consumer has
committed (criterion 1): no issue in this repository records a tracked
commitment to adopt the mechanism packages — the one tracked
external-driver commitment, the work-services first driver (#444),
covers the serve API rather than the mechanisms and is parked with its
engineering not started. The soak window (criterion 2) — two consecutive
minor releases and 90 days from v0.5.0 (2026-12-14), whichever is
longer — holds two minor releases, v0.6.0 and v0.7.0, with no breaking
change recorded in either, but only weeks of the 90 days, which cannot
complete before 2027-03-14. The genericity, API-ratchet and
coverage-floor gates are green through the window with no
mechanism-package exception open (criterion 3), and with this section
every minor since v0.5.0 carries its record (criterion 4). The v0
promise stays; the evaluation moves to v0.8.0, the roadmap's working
target for the first evaluation (runbooks/ROADMAP.md, "The v1.0 bar").

## v0.6.0

No mechanism surface changed in this release: the exported surface of
`effectledger`, `audit`, `gate` and `sandbox/profile.go` at v0.6.0
(2026-12-23) is identical to v0.5.0.

This section was added retroactively on 2026-12-29 (crux#438): the
record-keeping practice this file carries landed in #306 about two hours
after the v0.6.0 tag, so the release shipped with no section of its own.

v1.0 stability-bar evaluation at v0.6.0: not met. No second consumer has
committed, and the soak window — two consecutive minor releases and 90
days from v0.5.0 (2026-12-14), whichever is longer — had elapsed one
minor release and nine days. The v0 promise stays; the evaluation moves
to v0.7.0 (runbooks/ROADMAP.md, "The v1.0 bar").

## v0.5.0

The record starts after v0.5.0. Nothing in the mechanism surface changed
between v0.5.0 and the start of this file.
