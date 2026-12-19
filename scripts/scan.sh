#!/bin/sh
# Looks for secrets, AWS account IDs, email addresses and personal paths in
# every commit on the current branch, including commit messages.
# "gitleaks:allow" comments have no effect; allowed values go in .gitleaks.toml.
# Usage: scan.sh [repository]
set -eu

config=$(cd "$(dirname "$0")/.." && pwd)/.gitleaks.toml
gitleaks() {
	go run github.com/zricethezav/gitleaks/v8@v8.30.1 "$@" --config "$config" --ignore-gitleaks-allow --no-banner --redact --verbose
}
cd "${1:-.}"
messages=$(git log --format=%B)
gitleaks git --log-opts="-m HEAD" .
printf '%s\n' "$messages" | gitleaks stdin
