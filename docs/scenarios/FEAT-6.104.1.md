# FEAT-6.104.1: re-pinning the guest base's .deb files, and noticing when they are stale

The glibc guest base gets `git` and `make` from pinned Debian packages. Nothing in this repository changes when Debian publishes a security update, so a stale pin has to be looked for.

## What happens

1. Once a day a workflow with a read-only token reads the current `bookworm-security` index for `amd64` and `arm64`. It verifies the signature, requires an unexpired `Valid-Until`, and checks the index against the signed hash.
2. If either lock pins an older version than the security archive has, the run is red and names each package with both versions.
3. If something could not be checked, such as a failed fetch or a signature that does not verify, the run is red and says NOT CHECKED. It is green only when both architectures were checked.
4. The maintainer re-pins both locks with `repin-guest-debs.sh` (see `scripts/sandbox-image/README.md`).
5. On every change, CI reads the package list out of the pinned `GUEST_BASE_*` images without running them. A lock that requires a `perl-base` version the image does not carry is red.

## The guest base has its own image pins

`GUEST_BASE_AMD64` and `GUEST_BASE_ARM64` are used by `build-guest-base.sh` only. The kernel and rootfs builds keep `BUILDER_*`, so refreshing what ships in the guest does not change their toolchain image.

## This refresh

The locks were re-pinned from the signed `bookworm` snapshot of 2026-11-30 and `bookworm-security` snapshot of 2026-11-29, against the `bookworm-slim` images published 2026-11-24, which carry `perl-base 5.36.0-7+deb12u4`. Nine packages moved to their security versions, on both architectures.

## Not covered

The guest base is not composed or booted: that stage of `build-guest-base.sh` is not implemented yet. A stale pin is reported, not re-pinned automatically.
