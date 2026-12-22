#!/bin/sh
# Thaws the archived packs that a rustic restore needs, then waits until all of
# them are readable. Works without Rusticle: it needs only a POSIX shell, the AWS
# CLI 2, and a restore key and region in the usual AWS_* variables.
#
# Usage: thaw.sh <cold bucket> <pack list> [--speed <speed>] [--days <days>]
#
#   <pack list>  a file with one S3 key per line, as rustic's dry run gives them
#                through --warm-up-command and %paths
#   --speed      Bulk (the default, cheapest and slowest), Standard, or Expedited,
#                which Deep Archive doesn't offer
#   --days       the thaw window: how long the packs stay readable (default 7)
#
# It can be stopped at any time, because thaws carry on at AWS. Run it again with
# the same list to continue: it requests only packs that still need it.
set -eu

most=8 # requests at once
poll=${THAW_POLL_SECONDS:-300} # between checks

fail() {
	echo "thaw: $*" >&2
	exit 1
}
usage() { fail "usage: thaw.sh <cold bucket> <pack list> [--speed Bulk|Standard|Expedited] [--days <days>]"; }

[ $# -ge 2 ] || usage
bucket=$1 list=$2 speed='' days=''
shift 2
while [ $# -gt 0 ]; do
	[ $# -ge 2 ] || usage
	case $1 in
	--speed) speed=$2 ;;
	--days) days=$2 ;;
	*) usage ;;
	esac
	shift 2
done
case $speed in '' | Bulk | Standard | Expedited) ;; *) fail "--speed must be Bulk, Standard or Expedited, not $speed" ;; esac
case $days in 0* | *[!0-9]*) fail "--days must be a whole number of at least 1, not $days" ;; esac

export AWS_PAGER=
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' INT TERM

[ -r "$list" ] || fail "can't read the pack list $list"
grep . "$list" | sort -u >"$work/packs" || true
[ -s "$work/packs" ] || fail "$list names no packs. Either the restore needs none, or the dry run that writes the list failed."
if grep -Ev '^(.+/)?data/[0-9a-f]{2}/[0-9a-f]{64}$' "$work/packs" >"$work/invalid"; then
	fail "$list has a line that isn't a pack: $(head -n 1 "$work/invalid")"
fi
prefix=$(head -n 1 "$work/packs" | sed 's|data/../[0-9a-f]*$|data/|')

status() { # writes "<state> <class> <expiry> <size> <key>", separated by tabs, for each pack
	aws s3api list-objects-v2 --bucket "$bucket" --prefix "$prefix" --optional-object-attributes RestoreStatus --output text \
		--query 'Contents[].[Key,StorageClass,RestoreStatus.IsRestoreInProgress,RestoreStatus.RestoreExpiryDate,Size]' >"$work/listing" || return 1
	awk -F '\t' -v OFS='\t' -v now="$(date -u +%Y-%m-%dT%H:%M:%S)" '
		NR == FNR { wanted[$0]; next }
		$1 in wanted {
			if ($2 != "GLACIER" && $2 != "DEEP_ARCHIVE") state = "instant"
			else if ($3 == "True") state = "thawing"
			else if ($3 == "False" && substr($4, 1, 19) > now) state = "readable"
			else state = "archived"
			print state, $2, $4, $5, $1
			delete wanted[$1]
		}
		END { for (key in wanted) print "missing", "", "", "", key }
	' "$work/packs" "$work/listing" >"$work/status"
}
count() { grep -c "^$1	" "$work/status" || true; }

request() { # <key>
	if ! error=$(aws s3api restore-object --bucket "$bucket" --key "$1" \
		--restore-request "Days=$days,GlacierJobParameters={Tier=$speed}" 2>&1); then
		case $error in
		*"(RestoreAlreadyInProgress)"*) ;;
		*"(SlowDown)"* | *"(Throttling"* | *"(RequestLimitExceeded)"* | *"(ServiceUnavailable)"*) echo "$1" >>"$work/throttled" ;;
		*) echo "$error" >>"$work/errors" ;;
		esac
	fi
}
request_all() { # requests the packs in the file "queue", fewer at a time while AWS throttles them
	parallel=$most delay=1
	while [ -s "$work/queue" ]; do
		: >"$work/throttled"
		head -n "$parallel" "$work/queue" >"$work/batch"
		while IFS= read -r key; do request "$key" & done <"$work/batch"
		wait
		if [ -s "$work/errors" ]; then
			cat "$work/errors" >&2
			fail "AWS refused a request. Thaws already requested carry on. Fix the cause, then run this again."
		fi
		tail -n "+$((parallel + 1))" "$work/queue" | cat "$work/throttled" - >"$work/rest"
		mv "$work/rest" "$work/queue"
		if [ -s "$work/throttled" ]; then
			parallel=$(((parallel + 1) / 2))
			echo "AWS asked for fewer requests: continuing in $delay s with $parallel at a time"
			sleep "$delay"
			delay=$((delay < 32 ? delay * 2 : 60))
		else
			parallel=$((parallel < most ? parallel + 1 : most)) delay=1
		fi
	done
}

status || fail "can't list the bucket $bucket"
total=$(grep -c . "$work/packs")
missing=$(awk -F '\t' '$1 == "missing" { print $5; exit }' "$work/status")
[ -z "$missing" ] || fail "$(count missing) of $total packs are not in $bucket, for example $missing. Is it the right cold bucket?"
if [ "$(count instant)" = "$total" ]; then
	[ -z "$speed$days" ] || fail "Instant Retrieval needs no thaw, so --speed and --days can't be used"
	echo "All $total packs are in Instant Retrieval and need no thaw. Start the restore now."
	exit
fi
if [ "$speed" = Expedited ] && cut -f 2 "$work/status" | grep -q DEEP_ARCHIVE; then
	fail "Deep Archive doesn't offer Expedited. Choose Standard or Bulk."
fi
speed=${speed:-Bulk} days=${days:-7}

awk -F '\t' '$1 == "archived" { print $5 }' "$work/status" >"$work/queue"
if [ -s "$work/queue" ]; then
	awk -F '\t' -v speed="$speed" -v days="$days" '$1 == "archived" { n++; bytes += $4 }
		END { printf "Requesting %d packs (%.1f GB): %s, readable for %d days\n", n, bytes / 1e9, speed, days }' "$work/status"
	request_all
	echo "Every thaw is requested. You can stop this script and run it again later."
	requested=yes
fi

failures=0
while [ -n "${requested:-}" ] || [ "$(count thawing)" -gt 0 ]; do
	requested=''
	sleep "$poll"
	# A network fault shouldn't end a wait of many hours.
	until status; do
		failures=$((failures + 1))
		[ $failures -lt 12 ] || fail "can't check progress. Thaws carry on; run this again later."
		sleep "$poll"
	done
	failures=0
	[ "$(count missing)" = 0 ] || fail "$(count missing) packs were deleted from $bucket while thawing"
	[ "$(count archived)" = 0 ] ||
		fail "$(count archived) packs are archived again, because their thaw window closed. Run this again with a longer --days."
	echo "$(date '+%Y-%m-%d %H:%M') $((total - $(count thawing))) of $total packs are readable"
done
echo "All $total packs are readable until $(awk -F '\t' '$1 == "readable" { print $3 }' "$work/status" | sort | head -n 1). Start the restore now."
