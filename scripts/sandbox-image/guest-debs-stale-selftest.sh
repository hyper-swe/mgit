#!/usr/bin/env bash
# guest-debs-stale-selftest.sh — guest-debs-stale.sh reads the CURRENT signed
# bookworm-security index for both architectures and says whether the pinned .deb
# locks are stale: exit 0 not stale, 1 stale (packages named), 3 NOT CHECKED. A
# check that could not run must never read as a pass. Runs offline against a
# fixture mirror with a stub gpgv (the real-signature cases of verify-release.sh
# are in guest-debs-gpg-selftest.sh). Refs: FEAT-6.104.1
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
fails=0
ok() { echo "  PASS: $*"; }
bad() { echo "  FAIL: $*" >&2; fails=$((fails + 1)); }

W="$(mktemp -d "${TMPDIR:-/tmp}/stale-selftest.XXXXXX")" || { echo "mktemp failed" >&2; exit 1; }
cleanup() { find "$W" -type f -delete; find "$W" -depth -type d -empty -delete; }
trap cleanup EXIT

M="$W/mirror"
D="$M/dists/bookworm-security"
mkdir -p "$D/main/binary-amd64" "$D/main/binary-arm64" "$W/bin" "$W/locks"

NOW=1796000000          # a fixed clock for every case
LATER="Fri, 11 Dec 2026 00:00:00 UTC"   # after NOW
EARLIER="Sun, 01 Nov 2026 00:00:00 UTC" # before NOW

printf '#!/bin/sh\necho "[GNUPG:] VALIDSIG 0000 2026-10-14 0 4 0 22 8 01 0000"\nexit 0\n' > "$W/bin/gpgv-ok"
printf '#!/bin/sh\necho BAD signature >&2\nexit 1\n' > "$W/bin/gpgv-bad"
chmod +x "$W/bin/gpgv-ok" "$W/bin/gpgv-bad"
echo fake-keyring > "$W/keyring.gpg"

sha_of() { shasum -a 256 "$1" | cut -c1-64; }
# index <arch> <libssl3 version in the security archive>
index() {
  local f="$D/main/binary-$1/Packages"
  printf 'Package: libssl3\nVersion: %s\nArchitecture: %s\n' "$2" "$1" > "$f"
  xz -f "$f"
}
# release <Valid-Until line value, or empty for none> [suite]
release() {
  local until="$1" suite="${2:-bookworm-security}" a f
  {
    echo "-----BEGIN PGP SIGNED MESSAGE-----"; echo "Hash: SHA512"; echo
    echo "Codename: $suite"
    [ -n "$until" ] && echo "Valid-Until: $until"
    echo "SHA256:"
    for a in amd64 arm64; do
      f="$D/main/binary-$a/Packages.xz"
      echo " $(sha_of "$f") $(wc -c < "$f" | tr -d ' ') main/binary-$a/Packages.xz"
    done
    echo "-----BEGIN PGP SIGNATURE-----"; echo; echo "stub"; echo "-----END PGP SIGNATURE-----"
  } > "$D/InRelease"
}
# lock <arch> <pinned libssl3 version>
lock() { printf '# fixture\nlibssl3 %s %064d file:///unused_%s.deb\n' "$2" 1 "$1" > "$W/locks/guest-debs-$1.lock"; }
reset_good() {
  index amd64 3.0.20-1~deb12u1; index arm64 3.0.20-1~deb12u1; release "$LATER"
  lock amd64 3.0.20-1~deb12u1; lock arm64 3.0.20-1~deb12u1
}
# run [gpgv] [base url]: sets $out and $rc
run() {
  out="$(GPGV="${1:-$W/bin/gpgv-ok}" FETCH_BACKOFF=0 bash "$here/guest-debs-stale.sh" \
    --keyring "$W/keyring.gpg" --lock-dir "$W/locks" --base-url "${2:-file://$M}" --now "$NOW" 2>&1)"
  rc=$?
}
# expect <exit code> <text that must be in the output> <what>
expect() {
  if [ "$rc" -eq "$1" ] && printf '%s\n' "$out" | grep -qF -- "$2"; then ok "$3"
  else bad "$3: exit $rc (want $1), want text '$2' in: $out"; fi
}

echo "== guest debs stale-pin check self-test =="
reset_good; run
expect 0 "amd64: not stale" "current locks pass, amd64"
expect 0 "arm64: not stale" "current locks pass, arm64"

reset_good; index amd64 3.0.21-1~deb12u1; index arm64 3.0.21-1~deb12u1; release "$LATER"; run
expect 1 "security archive has a newer libssl3: pinned 3.0.20-1~deb12u1, security 3.0.21-1~deb12u1" "a stale lock fails and names the package"
expect 1 "arm64: STALE" "the stale architecture is named"

reset_good; index arm64 3.0.21-1~deb12u1; release "$LATER"; run
expect 1 "arm64: STALE" "one stale architecture is enough (the second one is read too)"
expect 1 "amd64: not stale" "the other architecture is still reported"

reset_good; release "$EARLIER"; run
expect 3 "NOT CHECKED" "an expired Release is NOT CHECKED, never a pass"
reset_good; release ""; run
expect 3 "NOT CHECKED" "a Release with no Valid-Until is NOT CHECKED"
reset_good; release "$LATER" bookworm; run
expect 3 "NOT CHECKED" "a Release for another suite is NOT CHECKED"

reset_good; run "$W/bin/gpgv-bad"
expect 3 "NOT CHECKED" "a bad signature is NOT CHECKED"
reset_good; run "$W/no-such-gpgv"
expect 3 "NOT CHECKED" "a missing gpgv is NOT CHECKED"
reset_good; printf 'tampered' >> "$D/main/binary-arm64/Packages.xz"; run
expect 3 "arm64: NOT CHECKED" "a tampered index is NOT CHECKED"
reset_good; run "$W/bin/gpgv-ok" "file://$W/no-mirror"
expect 3 "NOT CHECKED" "a failed fetch is NOT CHECKED"
reset_good; printf '# nothing pinned\n' > "$W/locks/guest-debs-amd64.lock"; run
expect 3 "amd64: NOT CHECKED" "a lock that pins nothing is NOT CHECKED"

# the comparison itself fails (a lock line with no version): the index verified, but nothing was compared
reset_good; printf 'libssl3\n' > "$W/locks/guest-debs-arm64.lock"; run
expect 3 "arm64: NOT CHECKED: the comparison did not run" "a comparison that fails is NOT CHECKED, never not stale"

# a stale architecture is not hidden by another that could not be checked
reset_good; index amd64 3.0.21-1~deb12u1; release "$LATER"; printf '# nothing pinned\n' > "$W/locks/guest-debs-arm64.lock"; run
expect 1 "amd64: STALE" "stale wins over NOT CHECKED in the exit status"
expect 1 "arm64: NOT CHECKED" "and the unchecked architecture is still said"

[ "$fails" -eq 0 ] && { echo "all checks passed"; exit 0; }
echo "$fails failure(s)" >&2
exit 1
