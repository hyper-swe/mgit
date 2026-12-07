#!/usr/bin/env bash
# guest-debs-stale.sh — are the pinned .deb locks stale against the CURRENT
# bookworm-security index? Refs: FEAT-6.104.1
#
#   guest-debs-stale.sh --keyring <debian-archive-keyring.gpg> [--lock-dir <dir>] \
#       [--base-url https://security.debian.org/debian-security] [--now <epoch>]
#
# Both architectures are always read. Each Release file's signature is verified
# (verify-release.sh), it must be unexpired at --now, and the index must match the
# hash the signed text lists, before anything is read from it.
#
# Exit: 0  both architectures were checked and neither is stale
#       1  at least one is stale (the packages are named)
#       3  not stale as far as it got, but something was NOT CHECKED
# A check that could not run never exits 0.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
GPGV="${GPGV:-gpgv}"
BASE_URL="https://security.debian.org/debian-security"
SUITE="bookworm-security"
LOCK_DIR="$HERE" KEYRING="" NOW=""
while [ $# -gt 0 ]; do
	case "$1" in
		--keyring) KEYRING="${2:-}"; shift 2 ;;
		--lock-dir) LOCK_DIR="${2:-}"; shift 2 ;;
		--base-url) BASE_URL="${2:-}"; shift 2 ;;
		--now) NOW="${2:-}"; shift 2 ;;
		*) echo "guest-debs-stale: unknown argument '$1'" >&2; exit 2 ;;
	esac
done
[ -n "$KEYRING" ] || { echo "guest-debs-stale: missing --keyring" >&2; exit 2; }
[ -n "$NOW" ] || NOW="$(date -u +%s)"
case "$NOW" in ''|*[!0-9]*) echo "guest-debs-stale: --now must be epoch seconds" >&2; exit 2 ;; esac

if ! command -v "$GPGV" >/dev/null 2>&1; then
	echo "guest-debs-stale: NOT CHECKED: '$GPGV' is not installed, so no Release signature can be verified" >&2
	exit 3
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/stale.XXXXXX")" || { echo "guest-debs-stale: NOT CHECKED: mktemp failed" >&2; exit 3; }
cleanup() { find "$WORK" -type f -delete; find "$WORK" -depth -type d -empty -delete; }
trap cleanup EXIT

fetch() { # fetch <url> <file>
	# the guard's output goes to a file: its watchdog outlives it and would hold a caller's pipe open.
	# A partial file is removed before the next attempt.
	"$HERE/../ci/guard-fetch.sh" -t 300 -b "${FETCH_BACKOFF:-30}" -c "rm -f '$2'" -n 3 -- \
		curl -fsSL -o "$2" "$1" >"$WORK/fetch.log" 2>&1 || { cat "$WORK/fetch.log" >&2; return 1; }
}

stale=0 unchecked=0
not_checked() { echo "$1: NOT CHECKED: $2"; unchecked=1; }

for arch in amd64 arm64; do
	lock="$LOCK_DIR/guest-debs-$arch.lock"
	if ! [ -f "$lock" ] || ! grep -Eq '^[^#[:space:]]' "$lock"; then
		not_checked "$arch" "$lock pins no package"; continue
	fi
	# a fresh Release per architecture, next to its index, so the two are read close together
	url="$BASE_URL/dists/$SUITE"
	fetch "$url/InRelease" "$WORK/$arch.InRelease" || { not_checked "$arch" "the Release could not be fetched"; continue; }
	fetch "$url/main/binary-$arch/Packages.xz" "$WORK/$arch.xz" || { not_checked "$arch" "the index could not be fetched"; continue; }
	if ! GPGV="$GPGV" VALID_AT="$NOW" bash "$HERE/verify-release.sh" "$KEYRING" "$WORK/$arch.InRelease" "$SUITE" \
		"main/binary-$arch/Packages.xz" "$WORK/$arch.xz" "$WORK" "$arch"; then
		not_checked "$arch" "the Release or the index did not verify"; continue
	fi
	xz -dc "$WORK/$arch.xz" >"$WORK/$arch.idx" || { not_checked "$arch" "the index could not be unpacked"; continue; }
	if found="$(python3 "$HERE/guest-debs-check.py" security --lock "$lock" --index "$WORK/$arch.idx" 2>&1)"; then
		echo "$arch: not stale"
	elif printf '%s\n' "$found" | grep -q '^security archive has a newer '; then
		printf '%s\n' "$found"
		echo "$arch: STALE: re-pin the lock (see README.md, Re-pinning the guest .deb lock)"
		stale=1
	else
		printf '%s\n' "$found" >&2
		not_checked "$arch" "the comparison did not run"
	fi
done

[ "$stale" -eq 0 ] || exit 1
[ "$unchecked" -eq 0 ] || exit 3
exit 0
