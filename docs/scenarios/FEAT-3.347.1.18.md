# Catch macOS test failures before release

A change can pass the Linux test suite and the tagged libkrun tests but still fail the full test suite on macOS. The macOS CI job now runs `go test ./... -count=1` after the tagged tests, so a platform-specific failure can be seen on the pull request rather than during release.

- **Before the fixture fix:** [Run 47711447986](https://github.com/hyper-swe/mgit/actions/runs/47711447986) at `0b4dd79b` exercised the added step. Both the ordinary and sealed cases of `TestExecPreservesReviewLeaseButRefreshesOrdinaryWorktree` failed at `sync_test.go:354` because the fixture expected `/bin/true`. All other jobs passed.
- **After the fixture fix:** On the same workflow change, [the macOS job in run 47670744014](https://github.com/hyper-swe/mgit/actions/runs/47670744014/job/146149024143) at `9a5e6435` passed.

The existing tagged checks still run. The release workflow is unchanged.
