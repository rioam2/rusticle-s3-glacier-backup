#!/usr/bin/env bash
# Checks the rustic behavior the design depends on, with made-up data in a
# temporary folder, and fails if any of it changes. Uses no network except to
# download rustic. docs/research/rustic-behavior.md explains the results.
# Needs curl, jq, openssl, about 8 GB of free disk, and a user other than root.
# Usage: check-rustic.sh [section ...]
# shellcheck disable=SC2086,SC2317 # splits $sha on purpose; sections are called by name
set -eu

here=$(cd "$(dirname "$0")" && pwd)
[ "$(id -u)" != 0 ] || { echo "root can read the packs this script makes unreadable; use another user" >&2; exit 1; }
work=$(cd "$(mktemp -d)" && pwd -P)
cleanup() {
	trap - EXIT
	for pid in $(jobs -p); do kill -9 -- "-$pid" 2>/dev/null || true; done
	wait 2>/dev/null || true
	chmod -R u+rwX "$work" && rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

### Helpers

sha=$(command -v sha256sum || echo shasum -a 256)

# The last rustic before file splitting changed, to make a repository to upgrade.
fetch_old_rustic() {
	case $platform in
	linux-amd64) target=x86_64-unknown-linux-musl sum=628b26785f3787fa1d52e61b3289493f483230a1ed6e86a84ae9c76d7a41a81e ;;
	linux-arm64) target=aarch64-unknown-linux-musl sum=35ccd40ff565b9760245dd391f9fef04c46778ce5e073d833288abe2e5eabd20 ;;
	darwin-amd64) target=x86_64-apple-darwin sum=ff0014a53f10965bc7852945ad4ac52532ad8af0efe5e4f4957dd330889946de ;;
	darwin-arm64) target=aarch64-apple-darwin sum=6df166f68876f1bd1e0965547542374877f04ab498cbb5e19b1b155844bce307 ;;
	esac
	mkdir "$work/old"
	curl -fsSL --retry 3 -o "$work/old/archive" \
		"https://github.com/rustic-rs/rustic/releases/download/v0.11.4/rustic-v0.11.4-$target.tar.gz"
	actual=$($sha <"$work/old/archive")
	[ "${actual%% *}" = "$sum" ] || { echo "checksum mismatch for rustic 0.11.4" >&2; return 1; }
	tar -xzf "$work/old/archive" -C "$work/old" rustic
}

# Nothing from the user's environment or rustic profiles reaches these runs.
use() { # <rustic binary> <repository>: later "${RUSTIC[@]}" calls use them
	RUSTIC=(env -i "HOME=$work/home" PATH=/usr/bin:/bin RUSTIC_NO_PROGRESS=true RUSTIC_NO_CACHE=true
		RUSTIC_PASSWORD=test "RUSTIC_REPOSITORY=$2/cold" "RUSTIC_REPO_HOT=$2/hot" "$1")
}

check() { # <what> <expected> <actual>
	if [ "$2" = "$3" ]; then echo "ok    $1: $3"; else echo "FAIL  $1: expected $2, got $3"; fi
}
check_that() { # <what> <test arguments>
	local what=$1
	shift
	if [ "$@" ]; then echo "ok    $what ($*)"; else echo "FAIL  $what (not true: $*)"; fi
}
note() { echo "      $*"; }
exit_code() { # also leaves the command's output in the file "output"
	local code=0
	"$@" >output 2>&1 || code=$?
	cat output >>log
	echo $code
}
says_done() { grep -q '^restore done' "$1" && echo yes || echo no; }
until_true() { # waits up to two minutes for a condition
	local end=$((SECONDS + 120))
	until "$@"; do
		[ $SECONDS -lt $end ] || { echo "FAIL  timed out waiting for: $*"; return 1; }
		sleep 0.02
	done
}

random() { # <seed> <bytes>: repeatable data that can't be compressed
	openssl enc -aes-128-ctr -K "$(printf '%032x' "$1")" -iv 00000000000000000000000000000000 </dev/zero 2>/dev/null | head -c "$2"
}
hashes() { (cd "$1" && find . -type f -exec $sha {} + | sort); }
details() { (cd "$1" && find . -type f | sort | while read -r f; do stat -c '%a %Y %n' "$f" 2>/dev/null || stat -f '%Lp %m %N' "$f"; done); }
named() { find "$1" -type f | sed 's|.*/||' | grep -E '^[0-9a-f]{64}$' | sort || true; } # skips files still being written
packs() { named "$1/data"; }
data_packs() { comm -23 <(packs "$1/cold") <(packs "$1/hot"); } # the hot folder holds only metadata packs
count() { grep -c . || true; }
files_in() { find "$1" -type f | count; }
bytes_in() { find "$1" -type f -exec cat {} + | wc -c | tr -d ' '; }
pack_mode() { while read -r p; do chmod "$1" "cold/data/${p:0:2}/$p"; done; }
freeze() { find cold -type f -exec chmod 000 {} +; } # like archived objects: listed with their size, but not readable

cat >"$work/record" <<'END'
#!/bin/sh
out=$1; shift
printf '%s\n' "$@" >>"$out"
END
chmod +x "$work/record"
# <list> <restore arguments>: the packs a restore needs, from a dry run
pack_list() {
	local list=$PWD/$1
	shift
	: >"$list"
	"${RUSTIC[@]}" --dry-run --dry-run-warmup --warm-up-batch 100 \
		--warm-up-command "$work/record $list %ids" restore "$@" >>log 2>&1
	sort -o "$list" "$list"
}

### Sections

pack_lists() {
	mkdir -p src/a src/b src/c
	for i in 1 2 3 4 5 6 7 8 9 10; do random $i 1500000 >src/a/$i; random 10$i 700000 >src/b/$i; done
	random 200 9000000 >src/a/large
	"${RUSTIC[@]}" backup --init --set-datapack-size 2MiB --as-path /source src >>log 2>&1
	data_packs . >first
	random 300 9000000 >src/c/later # a second snapshot, whose packs the first doesn't need
	"${RUSTIC[@]}" backup --as-path /source src >>log 2>&1
	snapshot=$("${RUSTIC[@]}" snapshots --json 2>>log | jq -r '[.. | objects | select(.tree?)] | sort_by(.time)[0].id')
	rm -r src/c
	freeze
	check "reading a cold pack is refused" 1 "$(exit_code cat "$(find cold/data -type f | head -1)")"

	pack_list whole "$snapshot" out-dry
	check "whole snapshot: packs missing from the list or listed needlessly" 0 "$(comm -3 first whole | count)"
	note "$(count <whole) packs listed, of $(data_packs . | count) in the repository"
	check "a dry run creates the restore folder" yes "$([ -d out-dry ] && echo yes || echo no)"
	check_that "restoring with unreadable packs fails" "$(exit_code "${RUSTIC[@]}" restore "$snapshot" out-refused)" -ne 0
	check "and does not print \"restore done\"" no "$(says_done output)"
	pack_mode 400 <whole
	check "exit code with only the listed packs readable" 0 "$(exit_code "${RUSTIC[@]}" restore "$snapshot:/source" out-whole)"
	check "whole snapshot: hashes match the source" same "$(cmp -s <(hashes src) <(hashes out-whole) && echo same || echo different)"

	mkdir want-files want-folder
	mkdir want-files/a want-files/b
	cp src/a/large src/a/3 want-files/a/ && cp src/b/7 want-files/b/
	cp src/b/* want-folder/
	for selection in files folder; do
		case $selection in
		files) args=("$snapshot:/source" --glob /a/large --glob /a/3 --glob /b/7) ;;
		folder) args=("$snapshot:/source/b") ;;
		esac
		freeze
		pack_list "$selection" "${args[@]}" "dry-$selection"
		check_that "selected $selection: fewer packs than the whole snapshot" "$(count <"$selection")" -lt "$(count <whole)"
		pack_mode 400 <"$selection"
		check "selected $selection: exit code with only the listed packs readable" 0 "$(exit_code "${RUSTIC[@]}" restore "${args[@]}" "out-$selection")"
		check "selected $selection: hashes match the source" same "$(cmp -s <(hashes "want-$selection") <(hashes "out-$selection") && echo same || echo different)"
		needless=0
		while read -r pack; do
			echo "$pack" | pack_mode 000
			[ "$(exit_code "${RUSTIC[@]}" restore "${args[@]}" "without-$selection-$pack")" != 0 ] || needless=$((needless + 1))
			echo "$pack" | pack_mode 400
		done <"$selection"
		check "selected $selection: listed packs the restore works without" 0 $needless
	done
}

correct_files() { comm -12 <(hashes src) <(hashes "$1" 2>/dev/null) | count; }
size() { wc -c <"$1" | tr -d ' '; }
partway() { [ "$(correct_files "$1")" -ge 3 ] && [ "$(size "$1/large")" = "$(size src/large)" ]; }
interrupted_restore() {
	mkdir src
	for i in 1 2 3 4 5 6 7 8 9 10 11 12; do random $i 1500000 >src/$i; done
	random 200 20000000 >src/large
	: >src/empty
	chmod 400 src/3
	touch -t 2001020304 src/*
	"${RUSTIC[@]}" backup --init --set-datapack-size 2MiB --as-path /source src >>log 2>&1
	pack_list all latest:/source dry
	pack_list of-large latest:/source --glob /large dry-large
	for signal in TERM KILL; do
		out=out-$signal
		# A named pipe in place of one pack holds the restore partway for as long as needed.
		pack=$(head -1 of-large) && blocked=cold/data/${pack:0:2}/$pack
		mv "$blocked" held && mkfifo "$blocked"
		"${RUSTIC[@]}" restore latest:/source $out >stopped 2>&1 &
		pid=$!
		until_true partway $out 2>/dev/null
		kill -$signal $pid
		code=0; wait $pid 2>/dev/null || code=$?
		rm "$blocked" && mv held "$blocked"
		case $signal in TERM) check "SIGTERM: exit code of a restore stopped partway" 0 $code ;; KILL) check "SIGKILL: exit code" 137 $code ;; esac
		check "SIG$signal: the stopped restore printed \"restore done\"" no "$(says_done stopped)"
		done_files=$(correct_files $out)
		check_that "SIG$signal: some files are correct, but not all" "$done_files" -lt "$(files_in src)"
		note "$done_files of $(files_in src) files correct when stopped"
		check "SIG$signal: a file has its final size but the wrong contents" "$(size src/large) different" \
			"$(size $out/large) $(cmp -s src/large $out/large && echo same || echo different)"
		pack_list remaining latest:/source $out
		check_that "SIG$signal: the same folder then needs fewer packs" "$(count <remaining)" -lt "$(count <all)"
		check_that "SIG$signal: and at least the one held back" "$(grep -c "$pack" remaining)" -eq 1
		note "$(count <remaining) of $(count <all) packs still needed"
		freeze
		pack_mode 400 <remaining
		check "SIG$signal: exit code when continued with only those packs readable" 0 "$(exit_code "${RUSTIC[@]}" restore latest:/source $out)"
		check "SIG$signal: the continued restore printed \"restore done\"" yes "$(says_done output)"
		check "SIG$signal: hashes match the source" same "$(cmp -s <(hashes src) <(hashes $out) && echo same || echo different)"
		check "SIG$signal: permissions and dates match the source" same "$(cmp -s <(details src) <(details $out) && echo same || echo different)"
		find cold -type f -exec chmod 600 {} +
	done
}

summary() { jq -r ".summary.$1"; }
upgrade() {
	old=$work/old/rustic new=$work/rustic
	mkdir -p src/small src/large src/image src/scaled
	for i in $(seq 1 1000); do random "$i" 100000 >src/small/$i; done
	for i in 1 2 3 4; do random 200$i 536870912 >src/large/$i; done
	for i in $(seq 1 100); do # like a disk image: data and empty space in whole 4 KiB blocks
		random "300$i" $((4096 * (1 + i * 37 % 700)))
		head -c $((4096 * (1 + i * 53 % 500))) /dev/zero
	done >src/image/disk
	random 4000 1073741824 >src/scaled/file
	for kind in small large image scaled; do
		mkdir $kind
		use "$old" "$PWD/$kind"
		chunks=()
		# Splitting 16 times smaller makes the rare difference 16 times more common, so it can be measured.
		[ $kind != scaled ] || chunks=(--set-chunk-size 64KiB --set-chunk-min-size 32KiB --set-chunk-max-size 512KiB)
		"${RUSTIC[@]}" backup --init ${chunks[@]+"${chunks[@]}"} src/$kind >>log 2>&1
		check "$kind: 0.11.4 reading everything again uploads" 0 "$("${RUSTIC[@]}" backup --force --json src/$kind 2>>log | summary data_added_files)"
		use "$new" "$PWD/$kind"
		before=$(bytes_in $kind/cold)
		"${RUSTIC[@]}" backup --json src/$kind 2>>log >first.json
		check "$kind: first 0.12.0 backup of unchanged files reads" 0 "$(jq '.summary | .files_new + .files_changed' first.json)"
		check "$kind: and uploads file contents" 0 "$(summary data_added_files <first.json)"
		note "the cold folder grew by $(($(bytes_in $kind/cold) - before)) bytes"
		"${RUSTIC[@]}" backup --force --json src/$kind 2>>log >forced.json
		total=$(summary total_bytes_processed <forced.json) added=$(summary data_added_files <forced.json)
		note "$kind: 0.12.0 reading everything again uploads $added of $total bytes, $(summary data_blobs <forced.json) chunks"
		case $kind in
		small) check "$kind: files under 512 KiB uploaded again" 0 "$added" ;;
		scaled)
			check_that "$kind: splitting did change" "$added" -gt 0
			check_that "$kind: under 2% is uploaded again" $((added * 50)) -lt "$total"
			;;
		*) check_that "$kind: under 2% is uploaded again" $((added * 50)) -lt "$total" ;;
		esac
		check "$kind: a second full read uploads" 0 "$("${RUSTIC[@]}" backup --force --json src/$kind 2>>log | summary data_added_files)"
		rm -r $kind
		[ $kind = small ] || rm -r src/$kind
	done

	# The same files with new inode numbers, as after copying them or on some network and merged disks.
	mkdir inode
	use "$old" "$PWD/inode"
	"${RUSTIC[@]}" backup --init --as-path /source src/small >>log 2>&1
	cp -Rp src/small src/copied
	changed() { "${RUSTIC[@]}" backup --dry-run --json --as-path /source "$@" src/copied 2>>log | summary files_changed; }
	check "new inode numbers: files 0.11.4 reads again" 0 "$(changed --ignore-ctime)"
	use "$new" "$PWD/inode"
	check "new inode numbers: files 0.12.0 reads again" 1000 "$(changed --ignore-ctime)"
	check "new inode numbers: with --ignore-inode" 0 "$(changed --ignore-ctime --ignore-inode)"
}

grouping() {
	mkdir -p src/photos src/music src/other
	for i in 1 2 3 4 5; do random $i 1000 >src/photos/$i; random 10$i 1000 >src/music/$i; random 20$i 1000 >src/other/$i; done
	backup() { # <label> <host> <time> <folders>
		local label=$1 host=$2 time=$3 hot cold
		shift 3
		hot=$(files_in hot/snapshots) cold=$(files_in cold/snapshots)
		"${RUSTIC[@]}" backup --json --group-by label --label "$label" --host "$host" --time "$time" "$@" 2>>log >snapshot.json
		echo "$(($(files_in hot/snapshots) - hot)) $(($(files_in cold/snapshots) - cold))" >>written
	}
	unmodified() { summary files_unmodified <snapshot.json; }
	"${RUSTIC[@]}" init >>log 2>&1
	backup photos nas '2026-01-01 03:00:00' src/photos
	check "a past time is recorded" 2026-01-01T03:00:00 "$(jq -r '.time[:19]' snapshot.json)"
	first=$(jq -r .id snapshot.json)
	backup other nas '2026-01-02 02:00:00' src/other
	check "another plan's snapshot is not used as parent" "null 0" "$(jq -r .parent snapshot.json) $(unmodified)"
	backup photos nas '2026-01-02 03:00:00' src/photos src/music
	check "after adding a folder, the parent is the plan's last snapshot" "$first" "$(jq -r .parent snapshot.json)"
	check "and its 5 files are not read again" 5 "$(unmodified)"
	second=$(jq -r .id snapshot.json)
	backup photos elsewhere '2026-01-03 03:00:00' src/music
	check "after removing a folder and changing host, the parent is still the plan's" "$second 5" "$(jq -r .parent snapshot.json) $(unmodified)"
	backup photos nas '2026-01-03 04:00:00' src/music
	backup photos nas '2026-01-04 03:00:00' src/music
	check "every backup writes one object under snapshots/, hot and cold, even if nothing changed" "6 1 1" "$(sort written | uniq -c | xargs)"
	"${RUSTIC[@]}" backup --dry-run --json --label photos src/photos src/music 2>>log >default.json
	check "without --group-by label, the changed folders and host lose the parent" null "$(jq -r .parent default.json)"

	forget() { "${RUSTIC[@]}" forget --dry-run --json --filter-label photos "$@" 2>>log >groups.json; }
	forget --group-by label --keep-daily 2
	check "retention by label: groups for the plan" 1 "$(jq length groups.json)"
	check "keeping 2 daily: snapshots kept, by their past dates" "2026-01-03T04 2026-01-04T03" \
		"$(jq -r '[.. | objects | select(.keep? == true) | .snapshot.time[:13]] | sort | join(" ")' groups.json)"
	forget --keep-daily 2
	check "retention with rustic's default grouping splits the plan" 4 "$(jq length groups.json)"
	"${RUSTIC[@]}" forget --dry-run --json --group-by label --keep-daily 2 2>>log >groups.json
	check "without a filter, each plan is its own group" 2 "$(jq length groups.json)"
}

unused_data() {
	mkdir -p src/dropped src/thinned kept
	for i in $(seq 1 30); do random "$i" 300000 >src/dropped/$i; random "10$i" 300000 >src/thinned/$i; done
	"${RUSTIC[@]}" backup --init --set-datapack-size 2MiB --as-path /source src >>log 2>&1
	old=$("${RUSTIC[@]}" snapshots --json 2>>log | jq -r '[.. | objects | select(.tree?)][0].id')
	rm -r src/dropped && rm src/thinned/*[13579] # whole packs, and parts of packs
	"${RUSTIC[@]}" backup --as-path /source src >>log 2>&1
	"${RUSTIC[@]}" forget "$old" >>log 2>&1
	freeze
	before=$(data_packs . | count)
	check "prune with unreadable cold packs, allowing no unused data" 0 "$(exit_code "${RUSTIC[@]}" prune --max-unused 0B --max-repack unlimited)"
	check_that "prune that may repack data packs fails" "$(exit_code "${RUSTIC[@]}" prune --max-unused 0B --max-repack unlimited --repack-cacheable-only=false)" -ne 0
	check "packs after the first prune (only marked for deletion)" "$before" "$(data_packs . | count)"
	check "exit code of the second prune" 0 "$(exit_code "${RUSTIC[@]}" prune --keep-marked 0s --max-unused 0B)"
	check_that "the second prune deletes unused packs" "$(data_packs . | count)" -lt "$before"
	note "$before data packs before, $(data_packs . | count) after"

	"${RUSTIC[@]}" repoinfo --json 2>>log >info.json
	check "repoinfo --json mentions unused data" no "$(grep -qi unused info.json && echo yes || echo no)"
	stored=$(jq '.index.blobs[] | select(.blob_type == "data") | .size' info.json)
	"${RUSTIC[@]}" --dry-run --log-level-dryrun debug prune >stats 2>&1
	note "$(grep 'unused size after prune' stats)"
	# Exact bytes from the debug statistics, for data packs that are partly used.
	unused=$(awk '/DebugStatsKey/ {data = partly = 0} /blob_type: Data/ {data = 1} /HasUnusedBlobs/ && /HasUsedBlobs/ {partly = 1}
		/unused_size:/ && data && partly {gsub(/[^0-9]/, ""); sum += $0} END {print sum + 0}' stats)
	# The same files alone in a new repository take exactly the space in use.
	use "$work/rustic" "$PWD/kept"
	"${RUSTIC[@]}" backup --init --as-path /source src >>log 2>&1
	used=$("${RUSTIC[@]}" repoinfo --json 2>>log | jq '.index.blobs[] | select(.blob_type == "data") | .size')
	check "unused bytes in partly used packs, from prune's debug statistics" $((stored - used)) "$unused"
}

has_packs() { [ "$(data_packs "$1" 2>/dev/null | count)" -ge "$2" ]; }
has_index() { [ "$(named "$1/cold/index" 2>/dev/null | count)" -ge 1 ]; }
added() { "${RUSTIC[@]}" backup --json --as-path /source src 2>>log | summary data_added_files; }
interrupted_upload() {
	mkdir src early saved
	random 1 1500000000 >src/file
	total=1500000000

	# Stopped before rustic first saves its index, which it does after 5 minutes or 50,000 chunks.
	use "$work/rustic" "$PWD/early"
	"${RUSTIC[@]}" init --set-datapack-size 4MiB >>log 2>&1
	"${RUSTIC[@]}" backup --as-path /source src >>log 2>&1 &
	pid=$!
	until_true has_packs early 10
	kill -TERM $pid
	code=0; wait $pid || code=$?
	check "exit code of a backup stopped by SIGTERM" 0 $code
	check "its snapshots, and index files" "0 0" "$(files_in early/cold/snapshots) $(files_in early/cold/index)"
	check_that "some packs were written, but not all" "$(bytes_in early/cold/data)" -lt $total
	note "$(data_packs early | count) packs, $(bytes_in early/cold/data) of $total bytes"
	check "stopped before the first index: the next backup uploads everything again" $total "$(added)"
	"${RUSTIC[@]}" --dry-run prune --keep-pack 30d >stats 2>&1
	orphans=$(sed -n 's/.*unindexed: *\([0-9]*\) packs.*/\1/p' stats)
	check_that "the first attempt's packs are left over, unindexed" "$orphans" -gt 0
	note "$(grep unindexed: stats)"
	random 2 1000 >src/extra
	"${RUSTIC[@]}" backup --as-path /source src >>log 2>&1
	before=$(data_packs early | count)
	"${RUSTIC[@]}" backup --force --as-path /source src >paused 2>&1 &
	pid=$!
	until_true grep -q 'starting to backup' paused
	kill -STOP $pid
	check "folders in the repository while a backup runs, with none for locks" "config data index keys snapshots" "$(cd early/hot && echo *)"
	check "exit code of pruning twice beside that backup" "0 0" \
		"$(exit_code "${RUSTIC[@]}" prune --keep-pack 30d) $(exit_code "${RUSTIC[@]}" prune --keep-pack 30d --keep-marked 0s)"
	check "snapshots at that moment, so the backup had not finished" 2 "$(files_in early/cold/snapshots)"
	check "unindexed packs deleted despite --keep-pack 30d" "$orphans" $((before - $(data_packs early | count)))
	kill -CONT $pid
	code=0; wait $pid || code=$?
	check "exit code of that backup" 0 $code
	rm src/extra
	rm -r early

	# Stopped after an index was saved. Small chunks reach 50,000 quickly.
	use "$work/rustic" "$PWD/saved"
	"${RUSTIC[@]}" init --set-datapack-size 4MiB --set-chunk-size 8KiB --set-chunk-min-size 4KiB --set-chunk-max-size 32KiB >>log 2>&1
	"${RUSTIC[@]}" backup --as-path /source src >>log 2>&1 &
	pid=$!
	until_true has_index saved
	kill -KILL $pid
	wait $pid 2>/dev/null || true
	check "snapshots after SIGKILL" 0 "$(files_in saved/cold/snapshots)"
	check_that "some packs were written, but not all" "$(bytes_in saved/cold/data)" -lt $total
	indexed=$("${RUSTIC[@]}" repoinfo --json 2>>log | jq '[.index.blobs[] | select(.blob_type == "data") | .data_size] | add')
	note "$(data_packs saved | count) packs, $(bytes_in saved/cold/data) bytes; $indexed bytes are in the saved index"
	for copy in none 30d 0d; do cp -R saved $copy; done
	for copy in none 30d 0d; do
		use "$work/rustic" "$PWD/$copy"
		[ $copy = none ] || for _ in 1 2; do "${RUSTIC[@]}" prune --keep-pack $copy --keep-marked 0s >>log 2>&1; done
		[ $copy != 30d ] || check "indexed packs lost by pruning twice with --keep-pack 30d" 0 \
			"$(comm -13 <(data_packs 30d) <("${RUSTIC[@]}" list indexpacks 2>>log | grep -oE '[0-9a-f]{64}' | sort -u) | count)"
		uploaded=$(added)
		case $copy in
		none) check "next backup without pruning uploads only what was not indexed" $((total - indexed)) "$uploaded" ;;
		30d) check "after pruning twice with --keep-pack 30d, the same" $((total - indexed)) "$uploaded" ;;
		0d) check "after pruning without it (as once packs are older than 30 days), everything" $total "$uploaded" ;;
		esac
	done
	use "$work/rustic" "$PWD/30d"
	check "restore after 30d: exit code" 0 "$(exit_code "${RUSTIC[@]}" restore latest:/source out)"
	check "restore after 30d: hashes match the source" same "$(cmp -s <(hashes src) <(hashes out) && echo same || echo different)"
}

options() {
	"${RUSTIC[@]}" init >>log 2>&1
	check "show-config has a [prune] section" no "$("${RUSTIC[@]}" show-config 2>>log | grep -q '^\[prune' && echo yes || echo no)"
	printf '[prune]\nkeep-pack = "30d"\n' >prune.toml
	check_that "a profile with [prune] is refused" "$(exit_code "${RUSTIC[@]}" -P "$PWD/prune" snapshots)" -ne 0
	for option in --keep-pack=30d --keep-marked=23h --max-unused=5% --repack-cacheable-only=true; do
		check "prune accepts $option" 0 "$(exit_code "${RUSTIC[@]}" prune "$option")"
	done
	check_that "prune refuses --keep-delete" "$(exit_code "${RUSTIC[@]}" prune --keep-delete=23h)" -ne 0
}

### Run the sections side by side, then print them in order

all="pack_lists interrupted_restore upgrade grouping unused_data interrupted_upload options"
[ $# -gt 0 ] || eval "set -- $all"
platform=$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
"$here/fetch-rustic.sh" "$platform" "$work/rustic"
fetch_old_rustic
mkdir "$work/home"
echo "$("$work/rustic" --version) on $platform; older repository made by $("$work/old/rustic" --version)"
set -m # gives each section its own process group, so that cleanup can stop all of it
for section in "$@"; do
	(
		trap - EXIT
		mkdir "$work/$section" && cd "$work/$section"
		use "$work/rustic" "$PWD"
		$section >result 2>errors # a failing command ends the section here, because of set -e
		echo finished >>result
	) &
done
wait
failed=0
for section in "$@"; do
	printf '\n== %s\n' "$section"
	sed '/^finished$/d' "$work/$section/result"
	# A section that stopped early must not look like a pass.
	if ! grep -q '^finished$' "$work/$section/result"; then
		echo "FAIL  stopped early"
		tail -n 20 "$work/$section/errors" "$work/$section/log" | sed "s|$work|WORK|g"
	fi
	if ! grep -q '^finished$' "$work/$section/result" || grep -q '^FAIL' "$work/$section/result"; then failed=1; fi
done
[ $failed = 0 ] && printf '\nAll checks passed.\n' || printf '\nSome checks FAILED.\n'
exit $failed
