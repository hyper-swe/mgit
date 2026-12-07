# Reproducible sandbox guest-image build (MGIT-30)

Scripted, SOUP-pinned build of the microVM guest images the sandbox boots — a
kernel + an ext4 rootfs (`mgit-guest` PID 1 + busybox), packaged as an install
**bundle** (`manifest.json` + artifacts) that `mgit sandbox image install
--from <dir>` consumes. This replaces the ad-hoc `/tmp` builds used during the
vzf live validation.

## What "reproducible" means here (SOUP guarantee, FR-17.31)

Every external input is **pinned by a content digest** and every
non-deterministic build knob is **fixed** ([`pins.env`](pins.env)):

- **kernel source** — pinned by `sha256` (a mirror rotation or tamper fails
  loud, never silently builds a different kernel);
- **toolchain + busybox** — pinned by image `@sha256` digest;
- **kernel config** — an explicit symbol list ([`vz-kernel.config`](vz-kernel.config)),
  asserted `=y` in the final `.config`;
- **clock / build identity / fs UUID** — fixed (`SOURCE_DATE_EPOCH`,
  `KBUILD_BUILD_{TIMESTAMP,USER,HOST}`, `ROOTFS_UUID`).

Result:

- **The vz kernel is bit-for-bit reproducible** — two builds from the pinned
  source + toolchain + config produce an identical `Image`; the recorded
  `VZ_KERNEL_IMAGE_SHA256` is asserted on every rebuild (fail-loud on drift).
- **The rootfs *content* is deterministic** — the `mgit-guest` binary is a
  reproducible build (`-trimpath -buildvcs=false -ldflags=-buildid=`), busybox
  is the pinned image's bytes, and every file's mtime is fixed. The ext4
  *container* is **not** bit-reproducible via stock `mke2fs` (it randomizes
  per-inode generation numbers with no flag to fix), so the **built image's
  digest is recorded in the bundle manifest and Ed25519-signed into
  `images.lock`** — the shipped bytes are the verification anchor, checked by
  `mgit sandbox image install` (sha256) and at boot (signature + digest). A
  bit-reproducible rootfs would require a deterministic image tool (e.g. a
  read-only squashfs root) and is tracked as a follow-up.

So the supply-chain property holds end to end: pinned inputs → a recorded,
signed output → verified on install and at boot.

## Prerequisites

- Docker (the kernel + rootfs build in the pinned `linux/arm64` builder image;
  works from an Apple Silicon Mac or a Linux host).
- Go (host toolchain, to build `mgit-guest`).
- `shasum` / `sha256sum`.

## Build a bundle

```bash
# darwin/arm64 (Apple Virtualization.framework): builds the vz kernel + rootfs
scripts/sandbox-image/build-bundle.sh darwin/arm64 out/bundle
```

`build-bundle.sh` writes `out/bundle/{vmlinux-arm64, rootfs-darwin-arm64.ext4,
manifest.json}`. Individual steps:

```bash
scripts/sandbox-image/build-kernel-vz.sh out/vmlinux-arm64   # vz kernel (reproducible)
scripts/sandbox-image/build-rootfs.sh   arm64 out/rootfs.ext4 # rootfs (content-deterministic)
```

`linux/amd64` / `linux/arm64` (firecracker): `build-bundle.sh linux/amd64`
fetches the pinned firecracker kernel (`fetch-kernel-fc.sh`, vendored from
firecracker-ci and sha256-verified) and builds the reproducible rootfs. The
firecracker kernel is vendored (not built by us) — a reproducible-by-us
firecracker kernel is a follow-up; its sha256 pin is the integrity anchor.

## Re-pinning the guest .deb lock (git and make)

`guest-debs-<arch>.lock` pins the Debian packages that give the glibc guest base `git` and
`make`. A pin goes stale when the security archive publishes a newer version of a pinned
package, or when the base image's own `perl-base` moves (the pinned `perl` requires that
exact version). The guest base has its own image pins in `pins.env`, `GUEST_BASE_*`; the
kernel and rootfs builds keep `BUILDER_*`.

Two checks report a stale pin:

- **Daily**, `.github/workflows/guest-pins.yml` runs `guest-debs-stale.sh`, which reads the
  current, signed `bookworm-security` index for both architectures. It exits 0 only when both
  were checked and neither is stale, 1 when one is stale (the packages are named), and 3 when
  nothing was found stale but something was NOT CHECKED (a failed fetch, a signature that does
  not verify, a Release past its `Valid-Until`).
- **On every change**, CI copies the package list out of the pinned `GUEST_BASE_*` images
  (`guest-base-files.sh`, which never runs them) and fails when a `.requires` file names a
  version the image does not carry.

Re-pin at least monthly, and whenever either check fails or a `GUEST_BASE_*` pin changes:

```
repin-guest-debs.sh --arch arm64 --main-snapshot <TS> --security-snapshot <TS> \
    --base-status <dpkg status of the composed base> --keyring <debian-archive-keyring.gpg> \
    --out-dir scripts/sandbox-image
```

It verifies each Release file's signature with `gpgv` (a `VALIDSIG` status line is required),
reads only the text between the signed-message header and the signature, refuses a file that is
not exactly one signed block or that names another suite, and checks each index's hash against
that signed text before reading the index (`verify-release.sh`; the keyring is the trust anchor,
so any key in it is accepted). It takes the higher version from bookworm and bookworm-security, and rewrites the lock and
the `.requires` file together. Run it for both architectures, then
`guest-debs-check.py security --lock <lock> --index <security Packages>` and
`guest-debs-check.py base --requires <requires> --status <base status>` must pass.

## Publish (all platforms)

`publish.sh` builds every platform's bundle into one directory — a combined
`manifest.json` covering all platforms, the per-platform artifacts, and a
`checksums.txt`:

```bash
scripts/sandbox-image/publish.sh out/publish              # darwin/arm64 + linux/{amd64,arm64}
scripts/sandbox-image/publish.sh out/publish linux/amd64  # a subset
```

Attach every file in the output directory to a GitHub release (owner-triggered).
`mgit sandbox image install` with no `--from` then fetches from the latest
release's assets, so a `brew install` user activates the sandbox with one
command.

## Install + run

```bash
cd <your mgit repo>
mgit sandbox image install --from out/bundle    # verifies sha256, signs, registers
mgit work wt --task-id T --sandbox --image <ref>
cd wt && mgit run -- echo ok                     # executes in the guest
```

## macOS: entitlement-sign the daemon (vzf)

Apple's Virtualization.framework refuses to start a VM unless the binary
carries `com.apple.security.virtualization`. Release/brew builds are signed;
a locally-built daemon must be signed once (ad-hoc, no Apple account):

```bash
codesign --force --sign - --entitlements build/darwin/vz.entitlements $(command -v mgit-sandboxd)
```

## Recording the kernel digest

After the first reproducible kernel build, record its `Image` sha256 in
`pins.env` as `VZ_KERNEL_IMAGE_SHA256=`; subsequent builds assert against it.

## Constraints

- No AI-attribution trailers in commits.
- The KVM validation host is referred to as "the Linux runner" — never its
  LAN IP, and never commit the IP.
