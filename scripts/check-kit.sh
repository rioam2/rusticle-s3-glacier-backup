#!/usr/bin/env bash
# Makes a recovery kit with the real service, then follows its commands with plain
# rustic and the kit's own thaw script, for each storage class, and compares the
# restored files. Does the same with the sample kit of every earlier format. No AWS
# account: the test server is moto, run by s3-test-server.py.
# Needs the built UI, go, python3, the AWS CLI, curl and network access to download
# moto and rustic.
# Usage: check-kit.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(cd "$(mktemp -d)" && pwd -P)
. "$here/s3-test-server.sh"
cleanup() {
	trap - EXIT
	[ -z "${server:-}" ] || kill "$server" 2>/dev/null || true
	wait 2>/dev/null || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

start_test_server
AWS_ENDPOINT_URL=$endpoint go -C "$here/.." test -tags s3 -count=1 -run '^TestTheKitRestoresEveryStorageClass$' -v ./internal/service
