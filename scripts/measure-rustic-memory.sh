#!/usr/bin/env bash
# Measures how much memory rustic needs as a repository grows, on this computer
# and in a Linux container with a memory limit. Prints one tab-separated row per
# process on stdout and notes on stderr. docs/research/rustic-memory.md explains
# the results. Not part of CI: the full run takes hours.
#
# Tiny chunks (average 190 bytes, 1 MiB in real use) stand in for large
# repositories. Data is made up, in a temporary folder, and removed at the end.
# Needs curl, jq, awk, openssl, a user other than root, and Docker for the
# container runs. Stops if free disk is short or a cell would pass 15 GB.
#
# Usage: measure-rustic-memory.sh [cell ...]
#   cells: c1 c2 c3 (100 files; 1, 3, 10 million chunks; c3 asks for 10.1)
#          f1 f2 f3 (1 million chunks; 10 thousand, 100 thousand, 1 million files)
#          f4       (10 million chunks in 100 thousand files)
#          x1       (1 million files and 10 million chunks)
#          s        (100 thousand chunks; 10, 100, 1000, 3000 snapshots)
#          k1 k2    (calibration: normal 1 MiB chunks, then tiny ones, same count)
# Settings (environment):
#   SCALE=1000       divide every size by this, for a quick check of the script
#   LIMITS="2g"      container memory limits to run, "" for none. Many: "3g 2g 1g"
#   CPUS=            container CPU limit, for example 2
#   KMIB=2048        size in MiB of the file in the calibration cells k1 and k2
#   VARIANT=         label for the rows; EXTRA_ENV="RAYON_NUM_THREADS=2" is passed to rustic
#   REPS=1           repeats of each measurement
#   EXPECT_OK_LIMIT=2g  a kill at this limit fails the run; at lower ones it is a result
#   BUDGET_GB=15     most disk to use, all cells together at their largest
#   SCENARIOS=       only these, for example "together-ls restore"; all of: backup snapshots ls
#                    estimate together-ls together-estimate restore
#   WORK_PARENT=     where the temporary folder goes (default $TMPDIR)
#   NO_NATIVE=1      skip the runs on this computer after the first backup
#   KEEP=1           keep the temporary folder
# shellcheck disable=SC2086 # splits argument lists on purpose
set -eu

here=$(cd "$(dirname "$0")" && pwd)
[ "$(id -u)" != 0 ] || { echo "run as a user other than root" >&2; exit 1; }
SCALE=${SCALE:-1} LIMITS=${LIMITS-2g} CPUS=${CPUS:-} VARIANT=${VARIANT:-base} EXTRA_ENV=${EXTRA_ENV:-}
REPS=${REPS:-1} EXPECT_OK_LIMIT=${EXPECT_OK_LIMIT-2g} BUDGET_GB=${BUDGET_GB:-15}
work=$(cd "$(mktemp -d "${WORK_PARENT:-${TMPDIR:-/tmp}}/rustic-memory.XXXXXX")" && pwd -P)
case $work in *" "*) echo "the temporary folder path has a space: $work" >&2; exit 1 ;; esac
failed=0
cleanup() {
	trap - EXIT
	for pid in $(jobs -p); do kill -9 -- "-$pid" 2>/dev/null || true; done
	docker rm -f "rustic-mem-$$" >/dev/null 2>&1 || true
	[ "${KEEP:-}" = 1 ] && echo "kept $work" >&2 || rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

AVG=${AVG:-190} # bytes per chunk with the settings below, measured; every cell checks it
CHUNKS=(--set-chunk-size 128B --set-chunk-min-size 64B --set-chunk-max-size 1KiB)
IMAGE=alpine:3.23

### Helpers

note() { echo "      $*" >&2; }
check() { # <what> <expected> <actual>
	if [ "$2" = "$3" ]; then echo "ok    $1: $3" >&2; else echo "FAIL  $1: expected $2, got $3" >&2; failed=1; fi
}
within() { # <what> <expected> <actual> <percent>
	local lo=$(($2 * (100 - $4) / 100)) hi=$(($2 * (100 + $4) / 100))
	if [ "$3" -ge "$lo" ] && [ "$3" -le "$hi" ]; then echo "ok    $1: $3 (claimed $2)" >&2; else echo "FAIL  $1: claimed $2 (within $4%), got $3" >&2; failed=1; fi
}
between() { # <what> <least> <most> <actual>
	if [ "$4" -ge "$2" ] && [ "$4" -le "$3" ]; then echo "ok    $1: $4" >&2; else echo "FAIL  $1: expected $2 to $3, got $4" >&2; failed=1; fi
}
mb() { awk -v b="$1" 'BEGIN{printf "%.0f", b/1048576}'; }
free_kb() { df -Pk "$work" | awk 'NR==2{print $4}'; }
scaled() { local v=$(($1 / SCALE)); echo $((v < 1 ? 1 : v)); }

# The folders use no cache and no profile, so nothing from the user's setup reaches a run.
base_env=(HOME="$work/home" PATH=/usr/bin:/bin:/usr/local/bin RUSTIC_NO_PROGRESS=true RUSTIC_NO_CACHE=true RUSTIC_PASSWORD=test)
mkdir -p "$work/home" "$work/bin"
sh "$here/fetch-rustic.sh" "$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')" "$work/bin/rustic"
version=$("$work/bin/rustic" --version)
have_docker() { command -v docker >/dev/null && docker info >/dev/null 2>&1 && [ -n "$LIMITS" ]; }
if have_docker; then
	arch=$(docker info --format '{{.Architecture}}' | sed 's/x86_64/amd64/;s/aarch64/arm64/')
	sh "$here/fetch-rustic.sh" "linux-$arch" "$work/bin/rustic-linux"
fi
echo "# $version; $(uname -sm); $(sysctl -n machdep.cpu.brand_string 2>/dev/null || true); SCALE=$SCALE VARIANT=$VARIANT EXTRA_ENV=$EXTRA_ENV CPUS=$CPUS" >&2

# Runs rustic processes side by side and records what each used. It runs on this
# computer and in the container, with no other tools than a shell and awk.
cat >"$work/runner.sh" <<'END'
#!/bin/sh
# runner.sh <folder> <name>...: runs rustic with the arguments in <folder>/<name>.args
out=$1; shift
[ -z "$RESTORE_DIR" ] || mkdir -p "$RESTORE_DIR"
cg=/sys/fs/cgroup
if [ -r $cg/memory.current ]; then
	( while :; do
		echo "$(cat $cg/memory.current) $(awk '$1=="anon"{a=$2} $1=="file"{f=$2} END{print a+0, f+0}' $cg/memory.stat)" >>"$out/samples"
		sleep 0.1
	done ) &
	sampler=$!
fi
if [ "$(uname -s)" = Darwin ]; then timeflag=-l; else timeflag=-v; fi
pids=
for name; do
	( start=$(date +%s)
	  /usr/bin/time $timeflag -o "$out/$name.time" "$RUSTIC_BIN" $(cat "$out/$name.args") >"$out/$name.out" 2>"$out/$name.err"
	  echo "$? $(($(date +%s) - start))" >"$out/$name.exit" ) &
	pids="$pids $!"
done
wait $pids
[ -z "${sampler:-}" ] || kill $sampler
if [ -r $cg/memory.peak ]; then
	echo "$(cat $cg/memory.peak) $(awk '$1=="oom_kill"{print $2}' $cg/memory.events)" >"$out/cgroup"
fi
# after the memory figures, so counting doesn't change them
[ -z "$RESTORE_DIR" ] || find "$RESTORE_DIR" -type f | wc -l | tr -d ' ' >"$out/restored"
END

snapshot_count() { find "$1/repo/snapshots" -type f | wc -l | tr -d ' '; }
want() { [ -z "${SCENARIOS:-}" ] || case " $SCENARIOS " in *" $1 "*) ;; *) return 1 ;; esac; }
rustic_native() { env -i "${base_env[@]}" "$work/bin/rustic" "$@"; }

### Data

dirs() { seq 0 $(($2 / 1000)) | sed "s|^|$1/|" | xargs mkdir -p; }
text() { # <folder> <files> <bytes each> <seed>: files with made-up contents, as chunks of 1 each
	dirs "$1" "$2"
	awk -v d="$1" -v n="$2" -v b="$3" -v seed="$4" 'BEGIN{srand(seed); for(i=0;i<n;i++){f=d "/" int(i/1000) "/" i; s=""; for(j=0;j<b;j+=8) s=s sprintf("%08x",int(rand()*4294967296)); printf "%s", s > f; close(f)}}'
}
random() { # <folder> <files> <bytes each> <seed>
	dirs "$1" "$2"
	for ((i = 0; i < $2; i++)); do
		openssl enc -aes-128-ctr -K "$(printf '%032x' $(($4 + i)))" -iv 00000000000000000000000000000000 </dev/zero 2>/dev/null |
			head -c "$3" >"$1/$((i / 1000))/$i"
	done
}
generate() { # <folder> <small files> <big files> <chunks in the big files>
	mkdir -p "$1"
	[ "$2" = 0 ] || text "$1/small" "$2" 64 1 # under the smallest chunk: one each
	[ "$3" = 0 ] && return
	local bytes=$(($4 * AVG / $3))
	if [ "$bytes" -ge 1048576 ]; then random "$1/big" "$3" "$bytes" 1000; else text "$1/big" "$3" "$bytes" 2; fi
}
mutate() { # <folder> <small files> <big files> <round>: a new tail on every 100th file, so a backup rereads them
	awk -v root="$1" -v small="$2" -v big="$3" -v round="$4" 'BEGIN{
		for(i=0;i<small;i+=100){p=root "/small/" int(i/1000) "/" i; printf "%s", "round" round "-tail-of-the-file" >> p; close(p)}
		for(i=0;i<big;i+=100){p=root "/big/" int(i/1000) "/" i; printf "%s", "round" round "-tail-of-the-file" >> p; close(p)}}'
}

### Measuring

nrun=0
# <cell> <platform: native|docker:limit> <scenario> <rep> <name=arguments>...
# Prints rows; leaves "$run" set to the folder with the results. Arguments hold {repo}, {src}, {rs}.
measure() {
	local cell=$1 platform=$2 scenario=$3 rep=$4 spec name args limit=${2#docker:}
	shift 4
	nrun=$((nrun + 1))
	run=$work/$cell/run$nrun
	mkdir -p "$run"
	local names=()
	for spec; do
		name=${spec%%=*} args=${spec#*=}
		if [ "$platform" = native ]; then
			args=${args//\{repo\}/$work/$cell/repo} args=${args//\{src\}/$work/$cell/source} args=${args//\{rs\}/$work/$cell/rs}
		else
			args=${args//\{repo\}//repo} args=${args//\{src\}//source} args=${args//\{rs\}//restore}
		fi
		echo "$args" >"$run/$name.args"
		names+=("$name")
	done
	cp "$work/runner.sh" "$run/runner.sh"
	rm -rf "$work/$cell/rs"
	mkdir -p "$work/$cell/rs" "$work/$cell/source"
	if [ "$platform" = native ]; then
		env -i "${base_env[@]}" RUSTIC_REPOSITORY="$work/$cell/repo" RESTORE_DIR="$work/$cell/rs" RUSTIC_BIN="$work/bin/rustic" $EXTRA_ENV \
			sh "$run/runner.sh" "$run" "${names[@]}"
	else
		# An empty page cache gives every run the same start: cached pages count against the container.
		docker run --rm --privileged --pid=host "$IMAGE" sh -c 'sync; echo 3 >/proc/sys/vm/drop_caches' >/dev/null 2>&1 || note "could not empty the page cache"
		docker run --rm --name "rustic-mem-$$" -m "$limit" --memory-swap "$limit" ${CPUS:+--cpus "$CPUS"} \
			-e HOME=/tmp -e RUSTIC_NO_PROGRESS=true -e RUSTIC_NO_CACHE=true -e RUSTIC_PASSWORD=test -e RUSTIC_REPOSITORY=/repo \
			-e RUSTIC_BIN=/rustic -e RESTORE_DIR=/restore ${EXTRA_ENV:+-e "$EXTRA_ENV"} \
			-v "$run:/m" -v "$work/bin/rustic-linux:/rustic:ro" -v "$work/$cell/repo:/repo" \
			-v "$work/$cell/source:/source:ro" "$IMAGE" sh /m/runner.sh /m "${names[@]}" || true
	fi
	local sum_rss=0 sum_fp=0 killed="" code secs rss fp
	for name in "${names[@]}"; do
		read -r code secs <"$run/$name.exit"
		if [ "$platform" = native ] && [ "$(uname -s)" = Darwin ]; then
			rss=$(awk '/maximum resident set size/{print $1}' "$run/$name.time")
			fp=$(awk '/peak memory footprint/{print $1}' "$run/$name.time")
		else
			rss=$(awk '/Maximum resident set size/{print $NF * 1024}' "$run/$name.time")
			fp=0
		fi
		[ "$code" = 0 ] || killed="$killed $name($code)"
		sum_rss=$((sum_rss + rss)) sum_fp=$((sum_fp + fp))
		printf '%s\n' "$VARIANT	$cell	$platform	$scenario	$rep	$name	$(mb "$rss")	$([ "$fp" = 0 ] && echo - || mb "$fp")	$secs	$code	-	-	-	-"
	done
	if [ -s "$run/cgroup" ]; then
		read -r peak oom <"$run/cgroup"
		read -r cur anon file < <(awk '{if($1>c)c=$1; if($2>a)a=$2; if($3>f)f=$3} END{print c, a, f}' "$run/samples")
		printf '%s\n' "$VARIANT	$cell	$platform	$scenario	$rep	total	$(mb "$sum_rss")	-	-	-	$(mb "$peak")	$(mb "$anon")	$(mb "$file")	$oom"
	else
		printf '%s\n' "$VARIANT	$cell	$platform	$scenario	$rep	total	$(mb "$sum_rss")	$(mb "$sum_fp")	-	-	-	-	-	-"
	fi
	if [ -n "$killed" ]; then
		if [ "$limit" = "$EXPECT_OK_LIMIT" ]; then echo "FAIL  $cell $scenario at $limit: stopped:$killed" >&2; failed=1; else note "$cell $scenario at $platform: stopped:$killed"; fi
		return 1
	fi
}

### Cells

# <name> <small files> <big files> <chunks in the big files> [snapshots]
run_cell() {
	local cell=$1 small=$2 big=$3 chunks=$4 snaps=${5:-0}
	small=$(scaled_or_zero "$small") big=$(scaled_or_zero "$big") chunks=$(scaled_or_zero "$chunks")
	[ "$big" -le "$chunks" ] || big=$chunks
	[ "$big" = 0 ] || [ "$chunks" -gt 0 ] || chunks=$big
	local files=$((small + big)) claimed=$((small + chunks))
	# disk: the source (a file takes at least 4 KiB), the repository and a restore, in kilobytes
	local src_kb=$(((small + big) * 4 + chunks * AVG / 1024)) repo_kb=$((claimed * 340 / 1024))
	local need_kb=$((2 * src_kb + repo_kb))
	[ "$need_kb" -le $((BUDGET_GB * 1048576)) ] || { echo "FAIL  $cell needs $((need_kb / 1048576)) GB, over the budget of $BUDGET_GB" >&2; failed=1; return; }
	[ "$(free_kb)" -gt $((need_kb + 3145728)) ] || { echo "FAIL  $cell needs $((need_kb / 1048576)) GB and less than 3 GB more is free; stopping" >&2; failed=1; return; }
	note "$cell: $small small + $big big files, $claimed chunks, about $((need_kb / 1048576)) GB of disk"
	local d=$work/$cell
	mkdir -p "$d"
	generate "$d/source" "$small" "$big" "$chunks"
	check "$cell: files made" "$files" "$(find "$d/source" -type f | wc -l | tr -d ' ')"

	local round=0 before rep platform
	local backup_args="backup --json --as-path /source {src}"
	measure "$cell" native build 1 "backup=backup --init --json ${CHUNKS[*]} --as-path /source {src}" || true
	check "$cell: files in the snapshot" "$files" "$(jq .summary.total_files_processed "$run/backup.out")"
	local blobs
	blobs=$(rustic_native -r "$d/repo" repoinfo --json 2>/dev/null | jq '[.index.blobs[] | select(.blob_type=="data") | .count] | add')
	within "$cell: chunks in the repository" "$claimed" "$blobs" 10
	note "$cell: repository $(du -sk "$d/repo" | cut -f1) KB for $blobs chunks"

	local platforms=()
	[ -n "${NO_NATIVE:-}" ] || platforms=(native)
	if have_docker; then for l in $LIMITS; do platforms+=("docker:$l"); done; fi
	local together=latest:/source restored=$files
	if [ "$cell" = x1 ]; then together=latest:/source/big restored=$big; fi # the whole snapshot and the source don't both fit
	for rep in $(seq 1 "$REPS"); do
		for platform in "${platforms[@]}"; do
			if want backup; then
				round=$((round + 1)); mutate "$d/source" "$small" "$big" $round
				before=$(snapshot_count "$d")
				measure "$cell" "$platform" backup "$rep" "backup=$backup_args" && check "$cell: snapshots after a backup" $((before + 1)) "$(snapshot_count "$d")"
			fi
			if want snapshots; then
				measure "$cell" "$platform" snapshots "$rep" "snapshots=snapshots --json" &&
					check "$cell: snapshots listed" "$(snapshot_count "$d")" "$(jq '[.. | objects | select(has("tree"))] | length' "$run/snapshots.out")"
			fi
			if want ls; then
				measure "$cell" "$platform" ls "$rep" "ls=ls --recursive latest:/source" &&
					between "$cell: entries listed (files and folders)" "$files" $((files + files / 500 + 10)) "$(wc -l <"$run/ls.out" | tr -d ' ')"
			fi
			want estimate && { measure "$cell" "$platform" estimate "$rep" "estimate=restore --dry-run latest:/source {rs}/x" || true; }
			for readonly in ls estimate; do
				want "together-$readonly" || continue
				local ro="ls=ls --recursive latest:/source"
				[ "$readonly" = ls ] || ro="estimate=restore --dry-run latest:/source {rs}/x"
				round=$((round + 1)); mutate "$d/source" "$small" "$big" $round
				if measure "$cell" "$platform" "together-$readonly" "$rep" "backup=$backup_args" "restore=restore $together {rs}/r" "$ro"; then
					check "$cell: together, restored files" "$restored" "$(cat "$run/restored")"
					check "$cell: together, restore done" yes "$(grep -q '^restore done' "$run/restore.out" "$run/restore.err" && echo yes || echo no)"
				fi
				rm -rf "$d/rs"
			done
		done
	done
	rm -rf "$d/source" # now only the repository and a restore are on disk
	for rep in $(seq 1 "$REPS"); do
		for platform in "${platforms[@]}"; do
			want restore || continue
			if measure "$cell" "$platform" restore "$rep" "restore=restore latest:/source {rs}/r"; then
				check "$cell: restored files" "$files" "$(cat "$run/restored")"
				check "$cell: restore done" yes "$(grep -q '^restore done' "$run/restore.out" "$run/restore.err" && echo yes || echo no)"
			fi
			rm -rf "$d/rs"
		done
	done
	rm -rf "$d"
}
scaled_or_zero() { if [ "$1" = 0 ]; then echo 0; else scaled "$1"; fi; }

# Snapshots: many small backups of one folder beside a small repository.
run_snapshots() {
	local d=$work/s count=0 n target
	mkdir -p "$d/source" "$d/rs"
	local chunks
	chunks=$(scaled 100000)
	generate "$d/source" 0 100 "$chunks"
	measure s native build 1 "backup=backup --init --json ${CHUNKS[*]} --as-path /source {src}" || true
	count=1
	mkdir -p "$d/tiny"
	for target in 10 100 1000 3000; do
		target=$(scaled $target)
		[ "$target" -gt "$count" ] || continue
		while [ "$count" -lt "$target" ]; do
			echo "$count" >"$d/tiny/file"
			rustic_native -r "$d/repo" backup --as-path /tiny "$d/tiny" >/dev/null 2>&1
			count=$((count + 1))
		done
		check "snapshots: in the repository" "$count" "$(find "$d/repo/snapshots" -type f | wc -l | tr -d ' ')"
		local platforms=()
		[ -n "${NO_NATIVE:-}" ] || platforms=(native)
		if have_docker; then for l in $LIMITS; do platforms+=("docker:$l"); done; fi
		for platform in "${platforms[@]}"; do
			measure s "$platform" "snapshots-$count" 1 "snapshots=snapshots --json" &&
				check "snapshots: listed" "$count" "$(jq '[.. | objects | select(has("tree"))] | length' "$run/snapshots.out")"
			[ "$platform" = native ] || continue # the container has no mount for the small folder
			echo "$count" >"$d/tiny/file"
			measure s native "backup-$count" 1 "backup=backup --json --as-path /tiny $d/tiny" && count=$((count + 1)) || true
		done
	done
	rm -rf "$d"
}

# Normal chunks, then tiny ones of the same number, to see what chunk size changes.
run_calibration() {
	local which=$1 d=$work/$1 mib chunks
	mkdir -p "$d/source"
	mib=$(scaled "${KMIB:-2048}")
	if [ "$which" = k1 ]; then
		random "$d/source/big" 1 $((mib * 1048576)) 7
		measure k1 native build 1 "backup=backup --init --json --as-path /source {src}" || true
		chunks=$(jq .summary.data_blobs "$run/backup.out")
		note "k1: $mib MiB in $chunks chunks of normal size: average $((mib * 1048576 / chunks)) bytes"
		echo "$chunks" >"$work/k1.chunks"
	else
		chunks=$(cat "$work/k1.chunks" 2>/dev/null || echo 1500)
		generate "$d/source" 0 1 "$chunks"
		measure k2 native build 1 "backup=backup --init --json ${CHUNKS[*]} --as-path /source {src}" || true
		within "k2: chunks" "$chunks" "$(jq .summary.data_blobs "$run/backup.out")" 5
	fi
	local platforms=()
	[ -n "${NO_NATIVE:-}" ] || platforms=(native)
	if have_docker; then for l in $LIMITS; do platforms+=("docker:$l"); done; fi
	local newbytes=$((mib * 1048576 / 4)) n=0
	[ "$which" = k1 ] || newbytes=$((chunks * AVG / 4))
	for platform in "${platforms[@]}"; do
		n=$((n + 1)); random "$d/source/new$n" 1 "$newbytes" $((100 + n)) # a quarter as much new data, so the backup has work to do
		measure "$which" "$platform" backup 1 "backup=backup --json --as-path /source {src}" || true
		measure "$which" "$platform" snapshots 1 "snapshots=snapshots --json" || true
		measure "$which" "$platform" ls 1 "ls=ls --recursive latest:/source" || true
		n=$((n + 1)); random "$d/source/new$n" 1 "$newbytes" $((100 + n))
		measure "$which" "$platform" together-ls 1 "backup=backup --json --as-path /source {src}" "restore=restore latest:/source {rs}/r" "ls=ls --recursive latest:/source" || true
		rm -rf "$d/rs"
		measure "$which" "$platform" restore 1 "restore=restore latest:/source {rs}/r" || true
		rm -rf "$d/rs"
	done
	rm -rf "$d"
}

printf '%s\n' "variant	cell	platform	scenario	rep	process	rss_mb	footprint_mb	seconds	exit	cgroup_peak_mb	cgroup_anon_max_mb	cgroup_file_max_mb	oom_kills"
cells=("$@")
[ ${#cells[@]} -gt 0 ] || cells=(k1 k2 c1 c2 c3 f1 f2 f3 f4 x1 s)
for cell in "${cells[@]}"; do
	case $cell in
	c1) run_cell c1 0 100 1000000 ;;
	c2) run_cell c2 0 100 3000000 ;;
	c3) run_cell c3 0 100 10100000 ;; # repositories hold about 0.5% fewer chunks than asked
	f1) run_cell f1 0 10000 1000000 ;;
	f2) run_cell f2 0 100000 1000000 ;;
	f3) run_cell f3 1000000 0 0 ;;
	f4) run_cell f4 0 100000 10000000 ;;
	x1) run_cell x1 1000000 100 9000000 ;;
	s) run_snapshots ;;
	k1 | k2) run_calibration "$cell" ;;
	*) echo "unknown cell $cell" >&2; exit 1 ;;
	esac
done
[ $failed = 0 ] || { echo "some checks failed" >&2; exit 1; }
echo "all checks passed" >&2
