# FEAT-6.114: sizing a guest for tools that need free space

Some tools refuse to run below a free-space floor, for example 512 MB. A
user needs to know how much a guest has and how to get more.

## Scenario

1. A user reads "Free space in the guest" in `docs/INSTALL-SANDBOX.md`.
2. They launch with the default policy. A fresh libkrun guest reports about
   half its memory free on `/tmp` and on `/home`.
3. Their work needs more. They launch with `--memory-mb 4096`, and both
   figures roughly double.

## Evidence and limits

The figures were read with `df` inside real guests: mgit 0.8.1, Linux,
libkrun, a Go base image, networking off, once at each memory size. The low
figures come from one test run, sampled every 10 seconds, so a shorter dip
would not be seen. Firecracker and vzf were not measured. No code changed.
