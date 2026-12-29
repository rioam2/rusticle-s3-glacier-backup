#!/bin/sh
# Collects the licenses and notices of what the image ships. The Dockerfile runs it on what it
# just built, so the files can't fall behind the versions in use. Needs GNU tar and curl.
#
# Fails if a part has no license file. The exception is Rust crates published without one:
# rustic/NO-LICENSE-FILE.txt lists them with the license that they declare.
# Usage: licenses.sh rustic <rustic program> <folder>
#        licenses.sh go <rusticle program> <folder>
#        licenses.sh ui <folder>
set -eu

top=$(cd "$(dirname "$0")/.." && pwd)

copy() { # <from> <to>: every license and notice below a folder. Fails if there is none
	mkdir -p "$2"
	(cd "$1" && find . -type f \( -iname '*licen[sc]e*' -o -ipath '*/licen[sc]es/*' -o -iname 'copying*' \
		-o -iname 'copyright*' -o -iname 'notice*' -o -iname 'patents*' \) \
		! -name '*.go' ! -name '*.rs' ! -name '*.a' ! -name '*.yml' -exec cp --parents -t "$2" {} +)
	chmod -R u=rwX,go=rX "$2" # Go's module cache is read-only, which would break copying the files out of the image
	rmdir "$2" 2>/dev/null || return 0
	echo "no license file in $1" >&2
	return 1
}
fetch() { curl -fsSL --retry 3 --create-dirs -o "$2" "$1"; }

case $1 in
rustic)
	version=$(sed -n 's/^version=//p' "$top/scripts/fetch-rustic.sh")
	# rustic contains Rust's standard library. The program names the commit it comes from.
	commit=$(grep -aom1 '/rustc/[0-9a-f]\{40\}' "$2" | sed -n '1s|/rustc/||p')
	[ -n "$version" ] && [ -n "$commit" ] || { echo "can't tell the version of rustic or Rust" >&2; exit 1; }
	mkdir -p "$3"
	out=$(cd "$3" && pwd)
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	for file in LICENSE-APACHE LICENSE-MIT; do
		fetch "https://raw.githubusercontent.com/rustic-rs/rustic/v$version/$file" "$out/$file"
	done
	for file in COPYRIGHT LICENSE-APACHE LICENSE-MIT; do
		fetch "https://raw.githubusercontent.com/rust-lang/rust/$commit/$file" "$out/rust/$file"
	done
	fetch "https://raw.githubusercontent.com/rustic-rs/rustic/v$version/Cargo.lock" "$tmp/rustic.lock"
	fetch "https://raw.githubusercontent.com/rust-lang/rust/$commit/library/Cargo.lock" "$tmp/rust.lock"
	# The lock files also list crates for other systems, so this collects more than is linked in.
	awk -F'"' '/^name = /{name = $2} /^version = /{version = $2} /^checksum = /{print name, version, $2}' \
		"$tmp/rustic.lock" "$tmp/rust.lock" | sort -u >"$tmp/crates"
	[ -s "$tmp/crates" ] || { echo "found no crates" >&2; exit 1; }
	mkdir "$tmp/downloads" "$tmp/unpacked"
	(cd "$tmp/downloads" && xargs -P 8 -n 3 sh -c '
		curl -fsSL --retry 3 -o "$0-$1" "https://static.crates.io/crates/$0/$0-$1.crate" &&
			echo "$2  $0-$1" | sha256sum --check --quiet' <"$tmp/crates")
	echo "These crates were published without a license file. This is what they declare:" >"$out/NO-LICENSE-FILE.txt"
	while read -r name version _; do
		crate=$name-$version
		tar -xzf "$tmp/downloads/$crate" -C "$tmp/unpacked"
		if ! copy "$tmp/unpacked/$crate" "$out/crates/$crate" 2>/dev/null; then
			{ printf '\n%s\n' "$crate"; awk '/^authors = /,/]$/ {print; next} /^(license|license-file|repository) = /' "$tmp/unpacked/$crate/Cargo.toml"; } >>"$out/NO-LICENSE-FILE.txt"
		fi
		rm -r "$tmp/unpacked/$crate"
	done <"$tmp/crates"
	;;
go)
	mkdir -p "$3"
	out=$(cd "$3" && pwd)
	cp "$(go env GOROOT)/LICENSE" "$(go env GOROOT)/PATENTS" "$out"
	modules=$(go version -m "$2" | awk '$1 == "dep" {print $2}')
	[ -n "$modules" ] || { echo "$2 lists no modules" >&2; exit 1; }
	for module in $modules; do
		copy "$(cd "$top" && go list -m -f '{{.Dir}}' "$module")" "$out/$module"
	done
	;;
ui)
	mkdir -p "$2"
	out=$(cd "$2" && pwd)
	# Vite writes this from the JavaScript packages in the bundle, but leaves out a missing license without failing.
	cp "$top/internal/service/web/dist/.vite/license.md" "$out/javascript.md"
	awk '/^## .* - [0-9]/{if (empty) exit; empty = $0; next} NF{empty = ""} END{if (empty) {print "no license file: " empty; exit 1}}' "$out/javascript.md" >&2
	# Vite doesn't list the fonts, the CSS packages or its own code that loads pages.
	for package in vite $(sed -n "s/^@import '\(@[^/']*\/[^/']*\|[^.@/'][^/']*\).*/\1/p" "$top"/ui/src/*.css | sort -u); do
		copy "$top/ui/node_modules/$package" "$out/$package"
	done
	;;
*) echo "unknown part: $1" >&2; exit 1 ;;
esac
