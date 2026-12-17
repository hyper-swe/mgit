Isolated reviews now use the planned evidence directory. Preparation rejects unsupported configurations. After upgrading, rebuild review images and recreate review maps with the new image digests.

### Upgrading isolated reviews

- libkrun: rebuild the base with `mgit sandbox base from`, or with `mgit sandbox base from <image>` for another image.
- Firecracker: rebuild the root filesystem with the guest helper of this release, then register it with `mgit sandbox image add --name <name> --kernel <kernel> --rootfs <rootfs> --cmdline <args>`.
- Then give each review map a new ID and the new image digest, and install it with `mgit sandbox review map install --file <map.json>`.

### Changed behaviour

`mgit rollback <hash>` now returns the task to that step: it undoes only the later steps and keeps the named one. Before, the whole task was undone. To undo a whole task, use `mgit rollback --task-id <id>` without a hash.

## mgit — a sandboxed, checkpointed working substrate for LLM coding agents

mgit gives a coding agent two things together: **containment** — its untrusted code (npm/pip installs, builds, tests) runs in a disposable per-task microVM, not on your machine — and a **checkpointed working substrate** — every step is a task-tagged micro-commit in an isolated `.mgit` store that never touches your real `.git`, so you review and land only the squashed result.

> **Beta.** The microVM sandbox is the differentiator; it is live-validated on Linux (libkrun/KVM, bundled in the Linux archives — ADR-016) and macOS (libkrun, Apple Silicon — the macOS default backend since ADR-010). Windows runs core mgit without the sandbox. See **Known limitations** in the [CHANGELOG](https://github.com/hyper-swe/mgit/blob/main/CHANGELOG.md).

### Highlights

- **Per-task microVM containment** — installs/builds/tests run in a disposable, hardware-isolated VM; a poisoned dependency burns the VM, not your host. Default-deny per-task egress allowlist; verified land (dual-hash + task binding + host-anchored attestation) through an airlock.
- **`mgit work`** — one command starts an agent on a task: a task-bound worktree with the agent's shell wired through `mgit run` into the sandbox.
- **Runs over your existing git repo** — a self-contained `.mgit` store; your project's `.git` is provably never mutated, and the base stays in sync with your local working state automatically (no manual sync).
- **Checkpointed, reviewable history** — task-tagged micro-commits; backtrack / fork / cherry-pick to course-correct; `squash --to-git | git apply` lands a byte-for-byte patch.
- **Multi-agent worktree isolation**, **REST + MCP** integration surfaces, dual-hash integrity, append-only audit.
- **Pure Go core** — `mgit` is a single static binary, zero CGO (Linux, macOS, Windows; amd64 + arm64); only the sandbox daemon links a hypervisor library.

### Quality

- 2,200+ automated tests, race-detector clean under `-race`, zero lint warnings, and the microVM behaviour proven on real hardware rather than only in unit tests.

### Install

Each archive below ships **two** host binaries: `mgit` and, where a
sandbox backend exists (Linux and macOS arm64), the `mgit-sandboxd`
daemon next to it. Homebrew installs both.

```bash
# Install script (macOS/Linux) — verifies checksums, and avoids the macOS
# quarantine trap below because curl does not set the attribute
curl -fsSL https://raw.githubusercontent.com/hyper-swe/mgit/main/install.sh | sh

# Homebrew (installs mgit + mgit-sandboxd)
brew install hyper-swe/tap/mgit

# Go — core mgit
go install github.com/hyper-swe/mgit/cmd/mgit@latest

# Go — the sandbox daemon. On Linux this is the firecracker build: it
# boots only a kernel + ext4 rootfs image, needs firecracker on PATH and
# refuses sandbox sync/export; the release archive's libkrun daemon runs
# the documented agent loop. On macOS the go-installed binary is unsigned
# and needs the virtualization entitlement. Prefer the release archive,
# or brew on macOS.
go install github.com/hyper-swe/mgit/cmd/mgit-sandboxd@latest

# Binary — download the archive below for your platform (contains both)
```

**macOS: a BROWSER-downloaded archive will not run until you clear
quarantine.** The install script above and Homebrew are unaffected — curl
and brew are not quarantine-aware apps, so the attribute is never set.
A browser download is: the binaries are ad-hoc signed (no notarization
yet), and on Apple Silicon Gatekeeper kills a quarantined ad-hoc-signed
binary outright — no dialog, just `zsh: killed` or a "cannot verify this
app is free of malware" alert. Both binaries are affected, and the
attribute survives extraction.

```bash
xattr -dr com.apple.quarantine mgit mgit-sandboxd lib
```

After that both run normally — the binaries are fine. The attribute is
written by the downloading app on your machine, so nothing in this build
can remove it; only notarization fixes the browser path. (MGIT-64)

The microVM sandbox also needs a guest image; see
[docs/INSTALL-SANDBOX.md](https://github.com/hyper-swe/mgit/blob/main/docs/INSTALL-SANDBOX.md).

**macOS: the archive carries libkrun.** `lib/` beside `mgit-sandboxd`
holds libkrun; extract the whole archive and keep `lib/` next to
`mgit-sandboxd`. libkrunfw still comes from Homebrew (see
docs/INSTALL-SANDBOX.md).

**Linux: the archive carries its hypervisor.** `mgit-sandboxd` in the
Linux archives links libkrun, and `lib/` beside it holds libkrun and
libkrunfw, so a Linux host needs only `/dev/kvm` and glibc 2.31 or newer.
Extract the whole archive and keep `lib/` next to `mgit-sandboxd`.
`linux_arm64` is build-verified and not boot-verified: it is built and
load-checked, but no hosted CI runner offers KVM on arm64.

**Source for the bundled kernel.** libkrunfw carries a Linux kernel
(GPL-2.0-only) that runs only inside the guest microVM. Its corresponding
source is attached to this release, under the signed checksums: the kernel
tarball (`libkrunfw-*-kernel-linux-*.tar.xz`), libkrunfw's patches,
configuration and build scripts (`libkrunfw-*-source.tar.gz`), and libkrun
(`libkrun-*-source.tar.gz`). The license texts are in each Linux archive's
`THIRD_PARTY/`.

### Pairs with [mtix](https://github.com/hyper-swe/mtix)

mgit + mtix form a closed loop for enterprise AI-driven development: mtix tracks *what to build*, mgit tracks *what was built*. Task IDs flow between both systems. The unit of failure is a task, not a session.
