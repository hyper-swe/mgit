#!/usr/bin/env bash
# guest-base-files.sh <amd64|arm64> <out-dir> — copy two files out of the guest
# base image pinned in pins.env (GUEST_BASE_*): its dpkg status, which the lock's
# .requires file is checked against, and the Debian archive keyring, which the
# index signatures are checked with. The image is never run. Refs: FEAT-6.104.1
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=pins.env
. "$HERE/pins.env"
ARCH="${1:?usage: guest-base-files.sh <amd64|arm64> <out-dir>}"
OUT="${2:?usage: guest-base-files.sh <amd64|arm64> <out-dir>}"
case "$ARCH" in
	amd64) pin="$GUEST_BASE_AMD64" ;;
	arm64) pin="$GUEST_BASE_ARM64" ;;
	*) echo "guest-base-files: unknown arch '$ARCH'" >&2; exit 2 ;;
esac
mkdir -p "$OUT"
"$HERE/../ci/guard-fetch.sh" -t 600 -c none:'a pull by digest is verified and resumed by the engine' -n 3 -- \
	docker pull "$pin"
# fetch-guard: the image is already local, pulled by the guarded `docker pull` above
cid="$(docker create "$pin")"
trap 'docker rm "$cid" >/dev/null' EXIT
docker cp -L "$cid:/var/lib/dpkg/status" "$OUT/status-$ARCH"
docker cp -L "$cid:/usr/share/keyrings/debian-archive-keyring.gpg" "$OUT/keyring-$ARCH.gpg"
echo "guest-base-files: $ARCH: wrote $OUT/status-$ARCH and $OUT/keyring-$ARCH.gpg from $pin"
