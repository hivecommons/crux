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
embed this file, so the record ships with the release.

## Unreleased

- None yet.

## v0.5.0

The record starts after v0.5.0. Nothing in the mechanism surface changed
between v0.5.0 and the start of this file.
