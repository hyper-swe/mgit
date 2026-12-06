# Installing the mgit sandbox (mgit-sandboxd + the guest base)

This is the distribution reference for mgit's containment pillar. Core mgit —
commit, worktree, squash, land-by-patch — works from a single `mgit` binary
with nothing here. You only need this page to turn on the **per-task microVM
sandbox** (`mgit run`, `mgit work --sandbox`).

> The README's "Enable the sandbox" walkthrough links here for the mechanics.

## The pieces

The sandbox has three distribution artifacts:

| Artifact | What it is | Where it lives |
|----------|-----------|----------------|
| `mgit` | Core CLI (pure Go, no CGO). | Host `PATH`. |
| `mgit-sandboxd` | Per-platform host daemon that owns the VMM (FR-17.16). It links libkrun, and the release archive carries libkrun beside it in `lib/` (on Linux, libkrunfw too). | Host, **next to `mgit`** or on `PATH`, with its `lib/` beside it. |
| Guest base | The Linux userspace the microVM boots; runs `mgit-guest` as PID 1. Under libkrun it is a **directory** you compose from any OCI image; under firecracker/vzf a kernel + ext4 rootfs. | Per repo, digest-pinned in `.mgit/sandbox/images.lock`. **Not** on host `PATH`. |

`mgit` locates `mgit-sandboxd` beside its own executable first, then on `PATH`
(`cmd/mgit/sandbox_connect.go`). Installing both into the same directory — which
every channel below does — is what makes `mgit run` find the daemon.

## Which backend, and what it costs you

Pick this before the prerequisites, because it decides what your agent loop can
do — the backends are not interchangeable:

| | macOS / libkrun | Linux / libkrun (the release archive) | Linux / firecracker (`go install`, source builds) |
|---|---|---|---|
| launch, exec, land | live-validated | live-validated (CI-gated) | live-validated (CI-gated) |
| hostile-guest containment (SEC-03) | yes | yes | yes |
| guest networking + live egress policy | yes | live-validated (CI-gated) | yes |
| host edits reach a **running** guest (`sandbox sync`) | yes | live-validated (CI-gated) | **refused** |
| artifact export (`sandbox export`) | yes | yes | **refused** |
| guest can write outside `/tmp`, `/etc`, its worktree and its home | yes | **no** (upstream, MGIT-89) | yes |

**Interactive sessions: interactive sessions in a guest are unsupported on
every backend in this build.** `mgit sandbox exec` carries no stdin (the
request has no stdin field) and gives the guest no TTY, and `mgit sandbox shell`
is refused on every backend with "interactive shell requires the KVM guest PTY
transport; use `mgit sandbox exec` for non-interactive commands" (measured on
0.7.5 with libkrun; the refusal is unconditional in the client). Run one-shot
commands with `mgit sandbox exec` or `mgit run`, and for an agent session use
the host-routed shell: `mgit work --sandbox` wires the agent's shell to the
task's worktree on the host, and for the routed agent families (Claude Code
and Codex, where hooks rewrite every shell call) routes its commands into the
guest; other harnesses are advisory only (`--require-routing` refuses them).
Serving the PTY transport is tracked as MGIT-320, not built.

**Where an agent runs: agents stay on the host by design.** The guest has no
`mtix` and no credentials, and in allowlist mode it can never reach the host's
loopback or private ranges (`egress/ipclass.go`): the guest cannot reach the
host's inbox, so nothing in a guest can wait on a wake. An agent keeps its loop
and its credentials on the host and sends commands into the guest. A host
bridge that runs one `sandbox exec` turn per wake is not built (MGIT-321).

**Which one you have:** `mgit-sandboxd --vmm` prints the VMM the daemon links
and where its libraries resolved, and `mgit doctor`'s `daemon/vmm` row says the
same. The Linux release archives carry the libkrun daemon from the first
release that bundles libkrun (see the CHANGELOG); earlier Linux archives, and
any `go install` or plain `go build` of the daemon on Linux, carry firecracker.
Each backend boots one shape of guest base (see "Provisioning the guest base"
below), and `mgit doctor`'s `base/boots` row sets the daemon's VMM against the
registered base's shape: firecracker with a composed directory, for example,
is a FAIL that names both and the command that fixes it.
Refs: MGIT-229, MGIT-230.4, ADR-016

libkrun and vzf share the worktree as a host **directory** over virtio-fs, so
the host can re-stage into it and read out of it. firecracker packs it into an
ext4 **image** at launch which the guest mounts; the host cannot write into a
mounted image without corrupting it, and there is no directory to export from.
Both refusals fail closed and name the backend.

The consequence is concrete: on firecracker, **every exec after launch runs
against the launch-time copy**. A loop that edits the host worktree between
rounds — review, fix, re-test — will test stale code unless it relaunches, and
relaunching destroys the provisioned environment that `sandbox policy` exists to
preserve. Use libkrun for that shape of loop. If each round gets a fresh
sandbox, or work only returns via `land`, firecracker is fine.

### Linux libkrun: what it does and does not do

Linux libkrun (what the Linux release archive ships; `-tags libkrun` in a
source build) was live-validated on
real KVM and is now gated in CI on every push — the boot that had "never
completed" on Linux does complete, and guest exec over vsock, `sandbox sync` of
file content, artifact export and the SEC-03 hostile-guest battery all hold
there exactly as on macOS (MGIT-87). One residual does NOT carry over,
measured on real hardware and upstream, and one difference mgit closes itself:

**Which user commands run as.** A guest exec — `mgit run`'s and `sandbox
exec`'s — runs as the daemon's own user inside the guest: the uid/gid the
daemon delivered the worktree and the composed base as (the libkrun share
maps no ids and the firecracker image copies inode owners, so that is the
identity a command can read the base and write the worktree as). The guest
gives it a passwd entry named `agent` and a home at `/home/agent`. A daemon
run as root delivers root-owned trees and its execs stay root. `--as-root`
escalates one command to root; the daemon records it as an `exec_privileged`
audit event. The guest reports the identity it ran as with every result, and
the verb prints `guest exec identity UNVERIFIED` on stderr when the daemon
cannot confirm it: a base composed before this version carries an older
guest agent that runs everything as root (recompose it with `mgit sandbox
base from <image>`), and the container backend does not switch identities
(MGIT-151).

- **The guest cannot write most of its image root.** `/tmp`, `/etc` and the
  mounted worktree are writable; anything else under `/` fails with `operation
  not supported`, so an agent can build and commit but cannot `apt install`
  or otherwise mutate the image.

  The cause is upstream and one errno wide. overlayfs calls
  `ovl_copy_fileattr()` on every file and directory copy-up, which issues
  `FS_IOC_GETFLAGS` on the lower inode; it tolerates `ENOTTY` and `EINVAL` as
  "this filesystem has no file attributes" and propagates anything else.
  Measured on the same guest kernel, same overlay options:

  ```
  libkrun macOS fs device : FS_IOC_GETFLAGS -> ENOTTY (25)      copy-up works
  libkrun Linux virtio-fs : FS_IOC_GETFLAGS -> EOPNOTSUPP (95)  copy-up fails
  ```

  No overlay option set changes it (`userxattr`, `index=off`, `metacopy=off`,
  `redirect_dir=off`, `xino=off` were all measured). `/etc` is writable anyway
  because mgit-guest probes for the refusal at boot and shadows that one
  directory with a tmpfs seeded from the image — which is what lets a networked
  guest start. Tracked as MGIT-89.
- **A deleted path is gone from the guest by the time `sandbox sync`
  returns.** libkrun's Linux virtio-fs caches name lookups for ~5 s (the same
  measurement on macOS returns 0.00 s), so on its own a guest could keep
  resolving a deleted name for those seconds. The sync does not report success
  until the guest itself agrees: it asks the guest to drop its caches, then
  checks from inside the guest, bounded, that every deleted path is gone
  (MGIT-192). Measured on a stock ubuntu-latest KVM host with the agent loop's
  own per-round canary (a host delete, a sync, an immediate `[ -e ]` in the
  guest): gone at once, and the delete-bearing sync took 42 ms (55 ms from an
  install.sh layout). As a second line of defense the sync empties a file
  before unlinking it, so a name that did linger would read as empty, never as
  the deleted contents. Creations and content edits reach the guest
  immediately. Refs: MGIT-90, MGIT-192, MGIT-230.2

Use libkrun when the loop needs host edits delivered into a running guest or
artifacts read back out — it now has working egress and live policy too, so
that combination is served on Linux (it was not before MGIT-89). Use a
firecracker source build when the agent must write across the image root,
e.g. `apt install`.

The exact capability set the CI gate asserts — and the tests that stand for
each gap — is `scripts/e2e/libkrun_linux_column.sh`. You do not build libkrun
yourself to use the release: the archive carries it (next section). Building it
from source, with the pinned versions, is `scripts/sandbox-image/build-libkrun.sh`.

## Platform prerequisites

- **Linux:** `/dev/kvm` present and read-writable by your user (`mgit doctor`'s
  `host/kvm` row opens it and says plainly when it is absent or refused), and glibc
  2.31 or newer (Ubuntu 20.04, Debian 11 and later). Nothing else: the release
  archive carries libkrun and libkrunfw in `lib/` beside `mgit-sandboxd`, and
  the daemon finds them there by itself (no `LD_LIBRARY_PATH`, no package to
  install). Keep `mgit-sandboxd` next to that `lib/` directory — see
  [the Linux archive](#the-linux-archive-and-what-it-carries). A daemon built
  from source without `-tags libkrun` is the firecracker build instead, which
  needs the `firecracker` binary on `PATH` and refuses `sync`/`export`.
- **macOS:** Apple Silicon (arm64), **macOS 14+**. The daemon links **libkrun**
  — the default backend since GA (ADR-010) — via CGO, and must be code-signed
  with the `com.apple.security.hypervisor` entitlement (the release archive and
  Homebrew bottle are already signed; see the go-install caveat below). The
  release archive carries libkrun in `lib/` beside `mgit-sandboxd` (install.sh
  and Homebrew put it in `<prefix>/lib/mgit`); keep them together.
  **libkrunfw, the guest kernel library, is never part of mgit's archive**: it
  comes from mgit's own Homebrew tap or from the curl installer's opt-in step
  ([below](#installing-libkrunfw-on-macos)).
  Intel Macs are not supported for the sandbox — they run core mgit only.

  The older Virtualization.framework backend (vzf, macOS 13+) remains in the
  tree behind `-tags vzf` and is not shipped. It is not a supported
  configuration; it exists so the seam stays exercised.
- **Windows and everything else:** no sandbox backend yet (epic MGIT-12); core
  mgit runs without containment.

### Installing libkrunfw on macOS

libkrunfw is the library the daemon's libkrun loads the guest kernel from. It
is a separate library under its own licenses, LGPL-2.1-only for the library
code and GPL-2.0-only for the bundled Linux kernel and the patches applied to
it. On macOS it is a separate install, not part of mgit's release archive. You get it in one of two ways.

**With Homebrew.** The mgit formula depends on `hyper-swe/tap/libkrunfw`, from
the same tap as mgit. Trust the tap once, then install mgit:

```bash
brew trust hyper-swe/tap
brew install hyper-swe/tap/mgit
```

**Trust comes first.** Homebrew trusts a formula you name on the command line,
but it refuses to load that formula's dependencies from a tap you have not
trusted, and it resolves dependencies before it fetches anything. Without the
trust step the install stops before it installs anything. If mgit is already
installed, `brew upgrade hyper-swe/tap/mgit` brings libkrunfw with it, and
`brew install hyper-swe/tap/libkrunfw` installs it on its own. The libkrunfw
keg holds both license texts, a notice and the source offer.

If you installed libkrunfw from another tap before, uninstall it first:
both formulas link `libkrunfw.5.dylib` into the Homebrew prefix.

**With the curl installer.** Run it with `MGIT_SANDBOX=1`:

```bash
curl -fsSL https://raw.githubusercontent.com/hyper-swe/mgit/main/install.sh | MGIT_SANDBOX=1 sh
```

After it installs mgit, the installer shows libkrunfw's name, version,
licenses and source, and asks before it downloads anything. If you answer
yes, it downloads libkrunfw as a separate file, checks it against that
download's `checksums.txt`, and installs it beside libkrun in
`<prefix>/lib/mgit`, with its license texts, notice and source offer in
`<prefix>/share/mgit/THIRD_PARTY/libkrunfw/`. With no terminal to ask on, set
`MGIT_LIBKRUNFW_ACCEPT=yes` (or `no`). Without `MGIT_SANDBOX=1` the installer
fetches nothing beyond mgit's own archive.

By default the installer downloads libkrunfw from the same release as the
mgit archive it just installed, where `libkrunfw_5.5.0_darwin_arm64.tar.gz`
and its `checksums.txt` are published. To use a mirror instead, set
`MGIT_LIBKRUNFW_BASE` to a location that holds those two files. A
curl-installed daemon also finds a Homebrew libkrunfw, so Homebrew works as
well.

> **Why mgit depends only on its own tap.** The formula once depended on
> libkrun from a third-party tap. Homebrew resolves dependencies before it
> fetches anything, so for a user who had not trusted that tap,
> `brew install hyper-swe/tap/mgit` installed *nothing at all*, not even core
> mgit, which never links libkrun. Refs: MGIT-75. libkrunfw now comes from the
> tap you install mgit from, and the one `brew trust hyper-swe/tap` step covers
> it. Refs: MGIT-306

The daemon looks for libkrunfw beside itself first (`lib/`, or
`<prefix>/lib/mgit` for an installed layout), then in the Homebrew prefix
(`/opt/homebrew/lib`) and the system library directories.

If you skip this step and try to start a sandbox anyway, nothing silently
degrades: libkrun cannot load libkrunfw, so no guest boots, and `mgit doctor`'s
`daemon/vmm` row says so together with the commands above.

**If the sandbox stops starting on a machine where it used to work**, check
that libkrunfw is still installed. `mgit doctor` names it: the `daemon/vmm` row
reports where libkrun and libkrunfw resolved, and `daemon/loads` names a
library the loader refused outright. To check it yourself:

```bash
brew list --versions libkrunfw            # is it installed?
brew install hyper-swe/tap/libkrunfw      # installs it again
```

Core mgit is unaffected throughout: only the daemon links these libraries.
Refs: MGIT-206

### libkrun builds must have networking enabled

Builds that link the **libkrun** backend — every macOS build, the Linux
release archive, and Linux builds using `-tags libkrun` — need a libkrun
**built with networking support**. The release archives' bundled libkrun is
checked for it before a release ships. This is not the default: upstream gates the
`krun_add_net_*` API behind an opt-in build flag, and a libkrun built without
it exports none of those symbols while still declaring them in its header — so
the failure is a bare missing-symbol error at link time.

It is a hard prerequisite rather than a nice-to-have: mgit attaches an explicit
network device to **every** sandbox in **every** mode, including `none`. With
no net device libkrun falls back to TSI (Transparent Socket Impersonation),
which proxies the guest's sockets through the host and hands it full egress. So
there is no NIC-less mode to degrade to — a libkrun without networking cannot
host a sandbox at all, and mgit-sandboxd refuses to start against one.

Check the library you have:

```bash
# macOS (the release archive's bundled copy)
nm -gU lib/libkrun.1.dylib | grep krun_add_net_unixgram
# macOS (a libkrun you built for a source build of the daemon)
nm -gU /path/to/your/libkrun.dylib | grep krun_add_net_unixgram
# Linux (the release archive's bundled copy)
nm -D lib/libkrun.so.1 | grep krun_add_net_unixgram
```

A match means networking is enabled. If there is none, rebuild libkrun with
`make NET=1` (upstream `containers/libkrun`), or install a package that enables
it. mgit's Homebrew tap carries no libkrun: the libkrun the release ships is
the one Homebrew installs with mgit.

### Building mgit-sandboxd from source on macOS

A source build links a libkrun you provide (built with `make NET=1`, as above,
and visible to pkg-config); the release's daemon is built by
`scripts/release/build-darwin-sandboxd.sh` with its own libkrun beside it.
Because libkrun is linked rather than tag-gated, cgo must find its
pkg-config. `make` derives this from a Homebrew libkrun when one is
installed; a raw `go build` needs it exported:

```bash
export PKG_CONFIG_PATH="/path/to/your/libkrun/prefix/lib/pkgconfig"
go build ./cmd/mgit-sandboxd/
```

Core `mgit` is unaffected — it is CGO-free and never links libkrun:

```bash
CGO_ENABLED=0 go build ./cmd/mgit/
```

## Installing the host binaries

### Homebrew (recommended)

```bash
brew trust hyper-swe/tap      # once; on Apple silicon macOS, for libkrunfw
brew install hyper-swe/tap/mgit
```

Installs `mgit` and, on Linux and macOS arm64, `mgit-sandboxd` alongside it.
The macOS bottle is signed with both the hypervisor (libkrun) and
virtualization (vzf) entitlements.

On Apple silicon macOS this also installs libkrunfw from the same tap
([above](#installing-libkrunfw-on-macos)), which is why the tap is trusted
first. On Linux and Intel macOS the formula has no dependency, and the trust
step changes nothing.

Whether a brew install is affected by the Gatekeeper quarantine issue below
is not yet verified — see the note in "Release archive".

### Release archive

Download `mgit_<version>_<os>_<arch>.tar.gz` from the
[releases](https://github.com/hyper-swe/mgit/releases) page. Linux and
macOS-arm64 archives contain **both** binaries; extract them into one directory
on your `PATH`. (Windows and Intel-macOS archives contain `mgit` only.) On
Linux, extract the **whole** archive: `mgit-sandboxd` needs the `lib/`
directory beside it.

### The Linux archive and what it carries

From the first release that bundles libkrun (see the CHANGELOG), a Linux
archive holds:

| Path | What |
|---|---|
| `mgit`, `mgit-sandboxd` | the host binaries; `mgit-sandboxd` links libkrun |
| `lib/libkrun.so.1`, `lib/libkrunfw.so.5` | libkrun (Apache-2.0) and libkrunfw, which carries the guest's Linux kernel (GPL-2.0-only; its glue is LGPL-2.1-only) |
| `THIRD_PARTY/` | their license texts, and `SOURCES.txt`, which names the source assets below |
| `guest/` | the Linux `mgit` and `mgit-guest` that `sandbox base from` injects |

The daemon finds `lib/` by its own run path (`$ORIGIN/lib`, and
`$ORIGIN/../lib/mgit` for an install that puts binaries in `bin/` and the
libraries in `lib/mgit/`). `install.sh` and Homebrew install that way:
`<prefix>/bin/mgit-sandboxd`, `<prefix>/lib/mgit/`, and the license texts in
`<prefix>/share/mgit/THIRD_PARTY/`; on Linux `install.sh` refuses to finish
quietly when the installed daemon does not load. The bundled libkrun finds libkrunfw beside itself
before any system copy, so the pair that ships is the pair that runs. Built
in ubuntu:20.04, the bundle needs glibc 2.31 or newer.

Because libkrunfw's kernel is GPL-2.0, **every release that bundles it
publishes its corresponding source** as release assets, under the same signed
checksums as the binaries: `libkrunfw-<v>-kernel-linux-<kernel>.tar.xz` (the
kernel source, byte-identical to kernel.org's), `libkrunfw-<v>-source.tar.gz`
(the patches, configuration and build scripts applied to it) and
`libkrun-<v>-source.tar.gz`.

`linux_arm64` is build-verified and not boot-verified: its archives are built
and load-checked like `linux_amd64`, but no hosted CI runner exposes KVM on
arm64, so no guest boots from them before a release. `linux_amd64` boots the
documented user path on every change. Refs: MGIT-229, MGIT-230.5, ADR-016

**macOS: a downloaded archive will not run until you clear quarantine.**
Any transfer that sets the `com.apple.quarantine` extended attribute — a
browser download, AirDrop, anything other than `scp` or a local build —
triggers this. The binaries are signed ad-hoc (`codesign --sign -`, no
notarization yet), and on Apple Silicon Gatekeeper kills a quarantined
ad-hoc-signed binary outright: `spctl -a -vv ./mgit-sandboxd` reports
`rejected`, and running either binary gets you `zsh: killed` with no dialog
and no explanation. **Both `mgit` and `mgit-sandboxd` are affected.** The
remedy is complete and verified — confirmed on a second Mac:

```bash
xattr -dr com.apple.quarantine mgit mgit-sandboxd lib   # lib/: the daemon's libkrun
```

After that, both binaries run normally; the binaries themselves are fine,
this is purely a distribution/signing gap.

**Upgrading: stop the running daemon before the installer runs.** An
installer replaces the binaries on disk, not a daemon that is running. A
`mgit-sandboxd` started by the previous release keeps serving its repository
at that release, and the new CLI talks to it without a word. So the new
release's daemon-side and guest-side changes are absent until that daemon
restarts (MGIT-221, measured with a 0.6.7 daemon answering a 0.6.8 CLI).
With the mgit you have now, before the install:

```bash
mgit sandbox daemons                          # every daemon on this host: PID, AGE, VERSION, ROOT, FLAGS
cd <repo> && mgit sandbox list                # nothing running there: `no sandboxes`
mgit sandbox daemons stop --repo-root <repo>  # drains and stops that repository's daemon
```

After the install, any sandbox command starts the daemon from the new
release. `mgit doctor`'s `daemon/serving-version` row compares the daemon
serving the current repository with the CLI. It states a mismatch with both
versions, the pid and this remedy. Stop only your own repositories'
daemons. A daemon serving another repository keeps its version until it is
stopped or goes idle.

**Upgrading by hand: replace the binaries, never overwrite them.** macOS caches
a binary's code signature per inode while a process runs from it, so writing
a new `mgit-sandboxd` over the installed file (`cp new mgit-sandboxd`,
`cp -f`, a shell `>`) while the daemon is running from it — which it normally
is — leaves an inode whose content no longer matches the cached signature, and
the kernel SIGKILLs every later exec of it, again with no words (`Killed: 9`);
the running daemon itself dies on its next page-in. Reproduced on demand
(MGIT-212): a daemon up from a scratch copy, the copy overwritten with other
signed bytes, the next `--version` killed, four `ASP: Security policy would not
allow process` lines in the kernel's log. Remove the old file
and copy the new one in (`rm mgit-sandboxd && cp new mgit-sandboxd`), or use
`install -m 0755`, which unlinks first — `install.sh` and Homebrew do this
for you. `mgit doctor`'s `daemon/loads` row names both this and the
quarantine case when the daemon is killed before it can run, and points at
the kernel's record: `log show --predicate 'process == "kernel"' --last 30m`
shows `AMFI … code signature` lines for each refused exec. Refs: MGIT-212

> Whether a Homebrew install carries the same problem is **not yet
> verified** — brew's own install step may or may not clear the quarantine
> attribute it inherits from whatever fetched the bottle. Treat this as an
> open question until confirmed one way or the other; update this note with
> the answer rather than assuming either direction. Refs: MGIT-64

### go install

```bash
# Core mgit — every platform
go install github.com/hyper-swe/mgit/cmd/mgit@latest

# The sandbox daemon
go install github.com/hyper-swe/mgit/cmd/mgit-sandboxd@latest
```

`go install` of the daemon **on Linux** builds the firecracker daemon — the
CGO-free default, which refuses `sandbox sync` and `sandbox export` (see the
backend table). For the agent loop on Linux use the release archive, or build
with `-tags libkrun` against your own libkrun (`PKG_CONFIG_PATH` pointed at its
`lib64/pkgconfig`). **On macOS** it produces
an *unsigned* binary that lacks the hypervisor entitlement, so libkrun will
refuse to start a VM (and it needs `PKG_CONFIG_PATH` set at build time, above).
Either sign it yourself —

```bash
codesign --force --sign - \
  --entitlements "$(go env GOPATH)/pkg/mod/github.com/hyper-swe/mgit@*/build/darwin/vz.entitlements" \
  "$(go env GOPATH)/bin/mgit-sandboxd"
```

— or, more simply, use Homebrew or the release archive on macOS.

## Provisioning the guest base

What the daemon boots depends on the backend, and the two are genuinely
different shapes:

| Backend | What it boots | How you provision it |
|---------|---------------|----------------------|
| **libkrun** (macOS, and the Linux release archive) | A **directory**: libkrunfw supplies the kernel, and the guest root is shared over virtio-fs. | `mgit sandbox base from <oci-image>` |
| firecracker (Linux source builds) / vzf (`-tags vzf`) | A kernel + ext4 **rootfs image**. | `mgit sandbox image install` |

With the macOS install or the Linux release archive, you want the first row.

### Compose a base from any Linux image (libkrun)

```bash
mgit sandbox image init                 # once per repo: create the signing trust root
mgit sandbox base from debian:12        # pull, compose, inject, pin, sign
```

That pulls a public OCI image straight from its registry — no Docker, no
container runtime, no daemon — composes it, injects `mgit` and `mgit-guest`,
then pins the composed tree by content digest and signs it into `images.lock`.
`mgit run` and `mgit work --sandbox` use it automatically from then on; you
never retype the digest.

**The bytes do not live in your repository.** A base is hundreds of megabytes
and thousands of files; unpacked into `.mgit/sandbox/base` it was walked by
every host test command that walks the tree — one pilot's `gofmt -l .` red-lit
on 757 files that were mgit's, not theirs. Composed bases live in a
machine-wide, content-addressed cache instead:

| | |
|---|---|
| Linux | `$XDG_CACHE_HOME/mgit/bases` (default `~/.cache/mgit/bases`) |
| macOS | `~/Library/Caches/mgit/bases` |
| override | `MGIT_BASE_CACHE=/absolute/path` |

Before a libkrun review launch, the daemon gives its own group read access to the composed base. The default cache sits under a directory only you can enter; if you point `MGIT_BASE_CACHE` at a directory other users can reach, members of the daemon's group can read the cached base.

Your repository keeps the pinned **digest** and no base bytes. The cache is
keyed by that digest, so:

- **several repos and agents on one machine share one copy.** The second repo
  to compose the same base pays a hash, not a re-unpack;
- **a recompose cannot disturb what someone else pinned.** Different bytes
  hash differently, so they land in a NEW entry beside the old one. Before
  this, recomposing in one worktree invalidated every other worktree's pin on
  the machine;
- **two agents composing the same base at once** end up with one complete
  entry, never a half-written one: each composes privately and publishes with
  an atomic rename, and the loser of the race simply drops its copy.

If a pinned base is missing from the cache — a fresh machine, or a cleaned
cache — launching fails closed and names the digest, the cache it searched,
what it was composed from, and the command that puts it back. mgit does not
re-fetch it silently, because a tag can resolve to a different image than the
one you pinned (see below), so a silent re-fetch could only fail the same
check or boot something you did not choose.

**Upgrading from an older mgit?** An in-tree `.mgit/sandbox/base` is moved
into the cache on the next `mgit sandbox base from` or the next launch, and
the move is announced. The digest is preserved, so whatever you had pinned
keeps resolving.

### A tag is a name that can point twice

`mgit sandbox base from golang:1.26-bookworm` resolves that tag to a digest
ONCE, pins the digest, and records the tag alongside as provenance. This
matters: the same tag resolved to two different images a day apart in the
field, and with a tag as the identity nobody could say whether upstream had
moved or the composition had changed.

Re-composing the same tag onto different bytes therefore produces a new cache
entry and says what changed, naming both digests — it never replaces the old
one. Every composition is appended to `.mgit/sandbox/base-provenance.jsonl`,
which `images.lock` cannot express because it holds one entry per name.

Keeping the old cache entry does not keep its reference launchable in this
repository. `images.lock` holds one current signed pin per name. A fresh boot
using the previous pin is refused and names both digests and the replacement
`--image` reference to use when relaunching. The old bytes are not deleted and
the signature and content checks still apply to the current pin.

Before switching that pin, recompose warns on stderr when a recorded sandbox
or worktree binding still names the old reference. Existing registrations are
not rewritten, and an already running VM is not restarted. Use the printed
remove-then-launch commands only when ready to replace the old sandbox: removal
tears down that sandbox, including a running VM. For example,
`mgit sandbox remove TASK && mgit sandbox launch --task-id TASK --worktree PATH --image base@sha256:DIGEST`
(substitute the printed task, worktree and current digest). Simply launching
again without removal is refused because that task is already bound. A sandbox
that has not booted yet still holds its original pin. If the registry cannot
be read, the warning says that its old-reference users cannot be determined.

**The digest is the identity; the tag is documentation.** A release RECORDS
the guest base image it was smoke-tested with — image name and digest, in
`internal/sandboxd/guestbase/release-base.json`, embedded in the binary — and
`mgit sandbox base from` with **no reference** composes exactly that, pulled
by digest. Every host that recomposes under the same release therefore gets
the same bytes, whatever the tag points at that day:

```
mgit sandbox base from                  # the base this release was smoke-tested with
mgit sandbox base resolve               # print that record (and prove the registry still serves it)
mgit sandbox base resolve debian:12     # what the tag points at NOW
```

Composing from a tag you name is still allowed — your toolchain may need
`node:22` — and the tag is resolved to a digest once and pinned. Several hosts
that did that at different moments can sit on different images; doctor says
so. Whether two hosts run the same base is a question about digests, and the
`base/currency` row names the resolved source and the composed base beside
the substrate version:

```
ok    base/currency — the guest base was composed by this substrate (0.6.8); source registry-1.docker.io/library/debian:12@sha256:9a2b…, base sha256:9e61…
```

Two hosts are on the same base exactly when that line agrees on `base
sha256:…`; compare `mgit doctor --json` on each (the row's `summary`) and
diff. The `base/release` row then compares your base with the release's
record and states a mismatch as a **difference**, never as ok:

```
ok    base/release  — the guest base is the image this release was smoke-tested with: registry-1.docker.io/library/debian:12@sha256:9a2b…
DIFF  base/release  — the guest base was composed from registry-1.docker.io/library/golang:1.26-bookworm@sha256:37a6… but this release was smoke-tested with registry-1.docker.io/library/debian:12@sha256:9a2b… — a different image, so the guest userspace is not the one this release was tested with
      remedy: recompose from this repository's own recorded source with `mgit sandbox base from registry-1.docker.io/library/golang:1.26-bookworm@sha256:37a6…`; the no-reference form `mgit sandbox base from` switches this repository to the release's tested image, which may lack the toolchain this repository's image carries. Or keep this image knowingly — this row then stays a stated difference
```

A `DIFF` is neither a pass nor a failure of the exit code: it is a stated
difference for you to read. A base registered from a directory with
`sandbox base set` has no OCI source, and both rows say so beside its digest.

**Pick the image your task's toolchain needs.** The base IS the environment
your agent works in, so start from something that already carries it:

```bash
mgit sandbox base from node:22          # JS/TS
mgit sandbox base from python:3.12      # Python
mgit sandbox base from golang:1.23      # Go
mgit sandbox base from debian:12        # general-purpose
```

Anything that is a Linux userspace works. Scratch and distroless images do
not — they have no shell, so an agent could not run a command in one, and
`base from` refuses them by name rather than letting you find out later.

**mgit ships no default base, deliberately.** With none registered, launching
fails closed and names the command above. That is not an oversight: mgit
redistributes no kernel and no userspace, and silently booting some image we
picked for you would put code you never chose inside your containment
boundary.

**Why this is safe even though you choose the contents.** The guest is the
UNTRUSTED side — that is the entire point of the VM boundary, and a poisoned
base burns a throwaway microVM. Everything that must stay protected is
enforced host-side and is unaffected by what the base contains: the private
store quarantine (SEC-03), the egress policy, the land airlock, and
attestation signing. What mgit still owes you is integrity of what you asked
for, so every blob is verified against its digest as it is pulled, and the
composed tree is pinned and signed before anything boots it.

Two things `base from` will warn or refuse about, because both fail
confusingly later:

- **Architecture.** libkrun uses hardware virtualization; there is no
  emulation to cross architectures with. An image built for another
  architecture is refused, naming both.
- **C library.** A glibc-linked tool inside a musl (alpine) base dies with
  "no such file or directory" naming its dynamic *loader*, not the binary you
  ran. A musl base is a legitimate choice, so this is a warning, not a
  refusal.

### Where the guest binaries come from

`mgit-guest` is PID 1 inside the guest and is meaningless on a host. Each
release archive therefore ships linux builds of `mgit` and `mgit-guest` in a
`guest/` directory beside the host binary, and `base from` injects them from
there — which is what makes a plain `brew install` enough to compose a base
with no Go toolchain and no source checkout.

They are always injected by mgit, overwriting whatever the image had at those
paths. An image that ships its own `/sbin/mgit-guest` must never end up
mediating exec, land and the control plane.

From a source checkout, `base from` cross-builds them instead. To use builds
you made yourself, pass `--guest-bin-dir <dir>` containing `mgit` and
`mgit-guest` built for `linux/<arch>`.

### When the guest and the daemon are from different builds

At launch the daemon and the guest confirm they speak the same exec protocol.
If the base was composed with an older mgit, the launch stops and says so:

```
guest is from a different mgit build than the daemon: the guest predates the
version handshake, the daemon is build v0.7.2; recompose this repository's
guest base with `mgit sandbox base from <image>`
```

Run the command it names, then launch again. The protocol number changes only
when the two ends can no longer talk, so most upgrades need no recompose.

### Repository context for image setup

Run `sandbox base from`, `sandbox base set`, `sandbox image add`,
`sandbox image install`, and `sandbox image init` from the owning repository
or one of its ordinary subdirectories. The first four change a shared
repository pin; `image init` generates or rotates its shared signing trust. From a linked worktree or sandbox-owned
directory they refuse before modifying files or contacting an image registry,
and name the owner repository to run them from.

### Bring your own directory

If you already have a Linux userspace tree — debootstrap output, an unpacked
container export, anything — register it directly:

```bash
mgit sandbox base set /path/to/rootfs-tree
```

Run this from the owning repository or an ordinary subdirectory of it. The
base pin is shared by that repository’s sandboxes. From a linked worktree or
a sandbox-owned directory, `base set` refuses before making changes and names
the owner repository to run it from.

Unlike `base from`, this does not write into the tree beyond injecting the two
mgit binaries: it is yours, so a tree missing the mount points the supervisor
needs (`/proc`, `/dev`, `/tmp`, `/mnt`) is reported rather than silently
completed.

### Install a kernel + rootfs image (firecracker / vzf)

The older backends boot a digest-pinned kernel and ext4 rootfs instead:

```bash
mgit sandbox image install                     # from the shipped release bundle
mgit sandbox image install --from <dir-or-url> # or a local dir / your own build
```

A `--from` source is a directory or `https://` base holding a `manifest.json`
plus the named `kernel` and `rootfs` artifacts. `manifest.json` maps
`"os/arch"` to the platform's artifacts, their pinned `sha256`, and the guest
`cmdline`:

```json
{
  "schema": 1,
  "images": {
    "linux/amd64":  { "kernel": "vmlinux", "kernel_sha256": "sha256:…", "rootfs": "rootfs-linux-amd64.ext4",  "rootfs_sha256": "sha256:…", "cmdline": "console=ttyS0 … root=/dev/vda ro rootfstype=ext4 init=/sbin/mgit-guest" },
    "darwin/arm64": { "kernel": "vmlinux-arm64", "kernel_sha256": "sha256:…", "rootfs": "rootfs-darwin-arm64.ext4", "rootfs_sha256": "sha256:…", "cmdline": "console=hvc0 root=/dev/vda ro rootfstype=ext4 init=/sbin/mgit-guest" }
  }
}
```

Install fails closed on any digest mismatch and is idempotent. Build your own
with `scripts/build-guest-image.sh out/rootfs.ext4`, or register one directly
with `mgit sandbox image add --kernel … --rootfs … --cmdline …`. The
reproducible, SOUP-pinned kernel + rootfs build is tracked by **MGIT-30**.

**Publishing is on hold (owner decision 2026-07-29 — ⛔ see
[RELEASE-CHECKLIST.md](release/RELEASE-CHECKLIST.md)):** the owner deferred
attaching bundles to releases, since publishing today would hand out an
artifact the libkrun migration intends to retire — and `base from` removes the
need for it. **`mgit sandbox image install` with no `--from` will not find
anything to fetch** — use `--from <local bundle dir>` (built with
`scripts/sandbox-image/build-bundle.sh`). The mechanism itself is unchanged
and live-validated; only the "attach to a GitHub release" step is paused.

## Git inside the guest

The guest gets your worktree's files and a private mgit store. It does not
get the repository's git history, and it does not get a `.git` file or
directory, because history is not allowed to reach the guest. A linked git
worktree's `.git` is a file that names a path on the host; that file is
not delivered either, at any depth.

So a git command in the guest, such as `git rev-parse HEAD`, finds no
repository, on a clone and on a linked worktree alike. `mgit sandbox launch`
prints a note when the worktree has git metadata.

If a command in the guest needs a repository, create one there. The guest
image must include git:

```
mgit sandbox exec --task-id X-1 -- sh -c 'git init -q && git add -A && git commit -qm base'
```

This history is the guest's own; it starts at the delivered files and is
not the host repository's. Commands that read a specific commit from the
host's history cannot work in the guest.

## Free space in the guest

On libkrun, what a command writes to `/tmp` or to its home directory (where
build caches usually live) is held in guest memory. The space each of those
reports grows with `--memory-mb`. The worktree is shared from the host and is
not part of these figures.

Measured with mgit 0.8.1 on Linux (libkrun), with a Go base image, networking
off, and a worktree under `/home` on the host:

| Guest memory | Free on `/tmp`, fresh guest | Free on `/home`, fresh guest |
|---|---|---|
| 2048 MB (the default policy) | 1014 MB | 1014 MB |
| 4096 MB | 1971 MB | 1971 MB |

During one long Go test run in the 2048 MB guest, sampled every 10 seconds,
the lowest figures were 590 MB on `/home` and 850 MB on `/tmp`. Free space
stayed above 512 MB in every sample. A larger build cache or larger temporary
files need more room. Ask for it at launch:

```
mgit sandbox launch --task-id X-1 --worktree <dir> --memory-mb 4096
```

`mgit work` takes the same flag. The host policy's `max_memory_mb` bounds what
a launch may ask for. Firecracker and vzf were not measured.

## Trust model

Whichever shape you provision, it is pinned by content digest and Ed25519
signed into **your repo's own** trust root (local-trust), and verified again
at boot: a base that changed under a running task fails the launch rather than
booting quietly. For `base from`, the resolved OCI reference — registry,
repository, tag and the digest the registry actually served — is recorded
alongside the tree digest and covered by the same signature, so provenance
cannot be rewritten without detection. A signed-by-the-project distribution
key is a separate, later upgrade (MGIT-61.4).

## Distribution decision: why the guest binary is not on host PATH

`mgit-guest` refuses to run off Linux and is PID 1 inside the microVM. On the
host `PATH` it would be misleading — an agent could invoke it and get nothing
useful. So the boundary is:

- **Host channels (brew / archive / go install)** put `mgit` + `mgit-sandboxd`
  on `PATH`.
- **The archive additionally carries** linux `mgit` + `mgit-guest` under
  `guest/`, not on `PATH`, for injection into a base.
- **A kernel+rootfs image** (firecracker / vzf) carries `mgit-guest` inside it,
  pinned in `images.lock`.

Refs: MGIT-44, MGIT-30, MGIT-61.15, MGIT-229, ADR-005, ADR-010, ADR-016, FR-17.15, FR-17.16

## Git in the guest

By default `mgit sandbox launch` gives the guest a repository of its own: the
delivered files as one base commit (`base: the files this sandbox was given`),
with a fixed identity and none of the host's history. It is made in process
from the staged tree, so no host git binary, configuration, hook or
environment variable takes part; if it cannot be made, the launch fails and
says so. A file your ignore rules match is delivered but is not in the base
commit, unless the task's base commit tracks it (for example, a file you added
to Git by force): then it is in the base, so `git status` and `git diff` show
edits to it. The guest's `.mgit` store is excluded from the base, and the
repository is the guest's: host sync leaves it alone. `--no-guest-repo` turns
it off, and the launch then prints how to make one in the guest if the
worktree has git metadata. The guest image needs git to use the repository;
the Linux user-path check (`scripts/e2e/linux_user_path.sh`, step 8c) composes
a base that has git, launches on it, and runs `git rev-parse HEAD`, `git status`
and `git diff` in a real guest as the exec identity. The release's recorded
base (debian:12) has no git.
