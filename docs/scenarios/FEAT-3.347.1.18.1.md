# The macOS libkrun job says what it runs, and ends if it hangs

## Situation

A contributor opens a red `libkrun backend (tagged build, macOS)` job. Its
test step runs the tagged libkrun path and then the whole untagged suite. A
step name that mentions only the tagged path sends the reader to the wrong
tests. With no timeout of its own, a hung test or download can hold the
macOS runner for the six-hour default.

## Red

`TestMacOSLibkrunJob_TheStepNamesBothSuitesAndTheJobIsBounded`, pushed alone
at `faa7169`, failed in CI run
[47828610384](https://github.com/hyper-swe/mgit/actions/runs/47828610384),
job `Test (linux/arm64, no KVM)`: the step name did not contain "full suite",
and the job stated no `timeout-minutes`.

## Green

The step is named "Build, vet and test the tagged path, then the full suite",
and the job has `timeout-minutes: 60`. The libkrun install allows three
attempts of 900 s each, which fits inside the bound; recent successful runs
of the job took about two to seven minutes.

The job name is unchanged. The commands the step runs are unchanged.
