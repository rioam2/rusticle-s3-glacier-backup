#!/bin/sh
# Downloads the pinned rustic for a platform and prints nothing unless it fails.
# Usage: fetch-rustic.sh <linux|darwin>-<amd64|arm64> <destination file>
#
# This sets the version and checksums. Tests also assert the version, so change it
# there too. If a checksum changes for the same version, find out why before
# updating it.
set -eu

version=0.12.0
case $1 in
linux-amd64) target=x86_64-unknown-linux-musl sum=c7dc0772bb6e81f9acdcd7c2642c076c99455b20e3a57b2dfc1b7caee0035184 ;;
linux-arm64) target=aarch64-unknown-linux-musl sum=192d0701216edecba4d523b5ce0e1183b3904140791789ee4974bf70b41b483b ;;
darwin-amd64) target=x86_64-apple-darwin sum=39e71b0c745a416de6258018e5a74cf5ee80749a6e14a55b686dd671d9ec529a ;;
darwin-arm64) target=aarch64-apple-darwin sum=a8f7ddf306bdad9dca7670fba9a009509300190f84fe7fb8efde5997ccd37348 ;;
*) echo "no pinned rustic for $1" >&2; exit 1 ;;
esac

mkdir -p "$(dirname "$2")"
tmp=$(mktemp -d "$2.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 -o "$tmp/archive" \
	"https://github.com/rustic-rs/rustic/releases/download/v$version/rustic-v$version-$target.tar.gz"
if command -v sha256sum >/dev/null; then actual=$(sha256sum <"$tmp/archive"); else actual=$(shasum -a 256 <"$tmp/archive"); fi
if [ "${actual%% *}" != "$sum" ]; then
	echo "checksum mismatch for rustic $version ($target): expected $sum, got ${actual%% *}" >&2
	exit 1
fi
tar -xzf "$tmp/archive" -C "$tmp" rustic
mv "$tmp/rustic" "$2"
