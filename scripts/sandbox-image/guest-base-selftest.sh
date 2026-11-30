#!/usr/bin/env bash
# guest-base-selftest.sh — the glibc guest base plan: built on the Debian slim
# image pinned by digest in pins.env, carries every pinned verification tool,
# is fetched fail-closed under the fetch guard, and stays under the size cap.
# Refs: FEAT-6.104
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
fails=0
ok() { echo "  PASS: $*"; }
bad() { echo "  FAIL: $*" >&2; fails=$((fails + 1)); }
# shellcheck source=scripts/sandbox-image/pins.env
. "$here/pins.env"

echo "== guest base plan self-test =="
for arch in amd64 arm64; do
  out="$(bash "$here/build-guest-base.sh" --print-plan "$arch" 2>&1)" || { bad "$arch: --print-plan failed: $out"; continue; }
  want="GUEST_BASE_$(echo "$arch" | tr a-z A-Z)"
  digest="${!want#*@}"
  printf '%s\n' "$out" | grep -q "^base $digest$" && ok "$arch: base is the pinned digest" || bad "$arch: base is not $digest"
  for t in go jre tlc golangci-lint node; do
    printf '%s\n' "$out" | grep -q "^tool $t " && ok "$arch: carries $t" || bad "$arch: missing $t"
  done
  # git and make come from pinned .deb files (the slim base has neither and the
  # guest has no network): "deb <package> <version> <sha256> <snapshot url>".
  for p in git make; do
    printf '%s\n' "$out" | grep -Eq "^deb $p [^ ]+ [0-9a-f]{64} https://snapshot.debian.org/archive/debian(-security)?/[0-9TZ]+/pool/.*\.deb$" \
      && ok "$arch: $p is a pinned .deb" || bad "$arch: $p is not a pinned .deb"
  done
  nd="$(printf '%s\n' "$out" | grep -c '^deb ')"
  [ "$nd" -ge 20 ] && ok "$arch: $nd pinned .deb files" || bad "$arch: only $nd pinned .deb files"
  # a lock for the other architecture must not pass: every file is this arch or arch-independent
  wrong="$(printf '%s\n' "$out" | grep '^deb ' | grep -Evc "_(${arch}|all)\.deb$")"
  [ "$wrong" -eq 0 ] && ok "$arch: every .deb is ${arch} or all" || bad "$arch: $wrong .deb file(s) are for another architecture"
  printf '%s\n' "$out" | grep -q '^fetch guard-fetch.sh .*-c ' && ok "$arch: fetched under the guard" || bad "$arch: not under the guard"
  printf '%s\n' "$out" | grep -q '^max-mib 1229$' && ok "$arch: size cap 1229 MiB (1.2 GiB)" || bad "$arch: no 1229 MiB cap"
  printf '%s\n' "$out" | grep -q '^network none$' && ok "$arch: no run-time network" || bad "$arch: network not none"
done

# The guest base has its own image pins: moving them must move the plan, and the
# kernel and rootfs builds keep their BUILDER_* pins. A throwaway copy of the
# scripts gets a different guest pin, so equal values cannot pass this by luck.
W="$(mktemp -d "${TMPDIR:-/tmp}/guest-base-selftest.XXXXXX")" || { echo "mktemp failed" >&2; exit 1; }
cleanup() { find "$W" -type f -delete; find "$W" -depth -type d -empty -delete; }
trap cleanup EXIT
cp "$here"/*.sh "$here"/*.env "$here"/*.lock "$W/"
other="sha256:$(printf '%064d' 7)"
for arch in amd64 arm64; do
  name="GUEST_BASE_$(echo "$arch" | tr a-z A-Z)"
  printf '%s=debian@%s\n' "$name" "$other" >> "$W/pins.env"
  # captured first: a grep -q on the pipe would end it early and fail the pipeline
  out="$(bash "$W/build-guest-base.sh" --print-plan "$arch" 2>/dev/null)"
  printf '%s\n' "$out" | grep -q "^base $other$" \
    && ok "$arch: the plan follows $name" || bad "$arch: the plan does not follow $name"
done
grep -l 'GUEST_BASE_' "$here/build-kernel-vz.sh" "$here/build-rootfs.sh" >/dev/null \
  && bad "a kernel or rootfs build reads a guest base pin" || ok "the kernel and rootfs builds do not read the guest base pins"

[ "$fails" -eq 0 ] && { echo "all checks passed"; exit 0; }
echo "$fails failure(s)" >&2
exit 1
