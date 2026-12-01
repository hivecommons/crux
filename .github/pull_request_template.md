## Summary

<!-- What does this PR change, and why? Name the files it touches: workflows, .github/scripts, release config (.goreleaser.yaml, Dockerfile*), README.md or runbooks/. -->

Fixes #<!-- issue number, if this PR resolves one -->

## Validation

<!-- Which commands did you run, and what did you check by hand? -->

## Checklist

See [CONTRIBUTING.md](https://github.com/hivecommons/crux/blob/main/CONTRIBUTING.md).

- [ ] Go changes come with tests for the behaviour they change, and the module still imports nothing from `github.com/hivecommons/hive`
- [ ] Workflow changes pin every action to a full commit SHA, and `bash .github/scripts/check-action-pins.sh .github/workflows` passes
- [ ] Changes to `.github/scripts/` pass the matching self-test: `test-check-action-pins.sh`, `test-coverage-floors.sh` or `test-file-size-ratchet.sh`
- [ ] Changes to `.goreleaser.yaml` or `Dockerfile.goreleaser` pass `goreleaser check` and `goreleaser release --snapshot --clean --skip=publish,docker,sign,sbom`
- [ ] A new runbook is linked from `runbooks/README.md`
- [ ] Commits are signed off (`git commit -s`)
