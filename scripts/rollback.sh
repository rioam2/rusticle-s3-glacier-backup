#!/bin/sh
# Returns the hot, cold and settings buckets to how they were at a chosen time,
# to undo tampering with a stolen key. docs/guides/roll-back-tampered-storage.md
# gives the full steps. Run it on your own computer with AWS admin credentials,
# never in the container. It needs only a POSIX shell, the AWS CLI 2 and jq.
#
# Usage: rollback.sh preview <settings block> <time> <preview file>
#        rollback.sh apply <preview file>
#
#   <settings block>  a file with the text from: terraform output -raw settings_block
#   <time>            in UTC, such as 2026-12-20T10:00:00Z. Changes made up to and
#                     in that second stay; later ones are undone.
#   <preview file>    where the preview writes its list, one change per line
#
# The preview changes nothing. Applying it makes only changes the preview lists.
# If the storage has changed since, it stops before the first one. If it fails
# partway, run it again with the same preview to do the rest.
set -eu

fail() {
	echo "rollback: $*" >&2
	exit 1
}
usage() { fail "usage: rollback.sh preview <settings block> <time> <preview file>, or rollback.sh apply <preview file>"; }

export AWS_PAGER=
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' INT TERM

# The changes that return one bucket to $time, from its list of versions. Object
# names can be chosen by an attacker, so they stay JSON everywhere.
# shellcheck disable=SC2016 # jq's variables, not the shell's
selection='
	def entry($change): {change: $change, bucket: $bucket, key: .Key, version: .VersionId, made: .LastModified};
	def utc: if test("^[0-9-]{10}T[0-9:]{8}([.][0-9]+)?(Z|[+]00:00)$") then . else error("unexpected time \(.)") end;

	input # fails if there is no list
	| [(.Versions // [])[], ((.DeleteMarkers // [])[] | .marker = true)]
	| group_by(.Key)[]
	# Newest first. S3 lists versions of the same second in that order already.
	| (reverse | sort_by([.IsLatest, (.LastModified | utc)]) | reverse) as $all
	| [$all[] | select(.LastModified[:19] <= $time[:19])] as $then
	# The list gives versions and delete markers apart, so it does not tell which
	# came last if both have the same second. S3 does, when asked for what is older.
	| first($then[] | select(.marker and .LastModified == $then[0].LastModified)) // null | . as $tied
	| (if $tied and any($older[]; . == [$then[0].Key, $then[0].VersionId]) then $tied else $then[0] end) as $old
	| if $all[0] == $then[0] then empty # nothing happened since
	elif $tied and $tied != $then[0] and $ask then
		{Bucket: $bucket, Prefix: .Key, KeyMarker: .Key, VersionIdMarker: .VersionId}
	elif $ask then empty
	elif $old == null or $old.marker then
		$all[0] | select(.marker | not) | entry("hide")
	else
		# An identical upload sent again is as good as the old version, so what is
		# under it stays. In another storage class it is not, because it may need a
		# thaw. That does not count in cold buckets, where it would only cause more
		# permanent deletes, and the backup key can not choose the class. shortcut: a copy of a file that was uploaded in parts gets
		# another ETag, so it would be copied each time; rustic never does that.
		first($all | to_entries[] | select(.value | .ETag == $old.ETag and .Size == $old.Size and (.marker | not)
			and ($kind == "cold" or .StorageClass == $old.StorageClass))) as {key: $n, value: $keep}
		# A later marker of the same second as $keep may be above it. Removing it is
		# harmless if not, because markers hold no data.
		| ($all[:$n] + [$all[$n:][] | select($n > 0 and .marker and .LastModified == $keep.LastModified and .LastModified[:19] > $time[:19])]) as $over
		| ($over[] | select(.marker) | entry("remove delete marker")),
		if $kind == "cold" then $over[] | select(.marker | not) | entry("DELETE FOREVER") + {uncovers: $keep.VersionId}
		elif any($over[]; .marker | not) then $keep | entry("copy back") + {class: .StorageClass}
		else empty end
	end'

select_from() { # <bucket> <hot|cold|settings> <true to ask about ties instead>
	jq -nac --arg bucket "$1" --arg kind "$2" --argjson ask "$3" --arg time "$time" --slurpfile older "$work/older" \
		"$selection" "$work/versions" || fail "can't tell how to roll back $1"
}
changes() { # writes every change that is still needed to the file "changes"
	jq -r '(.repositories[] | "hot \(.hot)", "cold \(.cold)"), "settings \(.settings_bucket)"' "$work/settings" >"$work/buckets"
	: >"$work/changes"
	while read -r kind bucket; do
		# The AWS CLI reads every page of the list.
		aws s3api list-object-versions --bucket "$bucket" --output json >"$work/versions" </dev/null ||
			fail "can't list the versions in $bucket"
		: >"$work/older"
		select_from "$bucket" "$kind" true >"$work/ties"
		while IFS= read -r tie; do
			aws s3api list-object-versions --cli-input-json "$tie" --no-paginate --output json >"$work/tied" </dev/null ||
				fail "can't list the versions in $bucket"
			jq -nc --argjson tie "$tie" 'input | .Versions[]? | select(.Key == $tie.Prefix) | [.Key, .VersionId]' "$work/tied" >>"$work/older" ||
				fail "can't tell the order of versions in $bucket"
		done <"$work/ties"
		select_from "$bucket" "$kind" false >>"$work/changes"
	done <"$work/buckets"
}
summary() { jq -r .change "$1" | sort | uniq -c; }

stopped() { fail "stopped partway. Fix the cause, then run this again with the same preview to do the rest."; }

# Markers whose names are plain ASCII, which every request format can carry.
batched='(.change == "remove delete marker" and (.key | test("[^!-~]") | not))'
send_markers() { # removes those markers, up to 1,000 in one request
	# shellcheck disable=SC2016 # jq's variables, not the shell's
	jq -nc "[inputs | select($batched)]"' | group_by(.bucket)[]
		| .[0].bucket as $bucket | range(0; length; 1000) as $i
		| {Bucket: $bucket, Delete: {Quiet: true, Objects: [.[$i:$i + 1000][] | {Key: .key, VersionId: .version}]}}' "$work/changes" >"$work/requests"
	while IFS= read -r request; do
		printf '%s' "$request" >"$work/request" # too long for an argument
		# The AWS CLI succeeds even if S3 refused some names, which are then in the answer.
		if ! aws s3api delete-objects --cli-input-json "file://$work/request" --output json >"$work/answer" </dev/null ||
			{ [ -s "$work/answer" ] && ! jq -e '.Errors // [] | . == []' "$work/answer" >"$work/log"; }; then
			cat "$work/answer" >&2
			stopped
		fi
	done <"$work/requests"
}
send() { # <AWS command> <jq filter that turns a change into its request>
	jq -ac "$2" "$work/changes" >"$work/requests"
	[ -s "$work/requests" ] || return 0
	# Several at once. The first refusal stops the rest.
	# shellcheck disable=SC2016 # expanded by the inner shell
	tr '\n' '\0' <"$work/requests" | xargs -0 -n 1 -P 8 sh -c '
		aws s3api "$0" --cli-input-json "$1" >/dev/null || { echo "AWS refused $0 $1" >&2; exit 255; }' "$1" ||
		stopped
}

case ${1:-} in
preview)
	[ $# = 4 ] || usage
	time=$3 file=$4
	jq -e '.version == 1' "$2" >"$work/log" 2>&1 || fail "$2 doesn't hold a settings block this script understands"
	jq -c . "$2" >"$work/settings"
	jq -ne --arg time "$time" '$time | (fromdate | todate) == . and fromdate <= now' >"$work/log" 2>&1 ||
		fail "the time must be in the past and in UTC, such as 2026-12-20T10:00:00Z, not $time"
	[ ! -e "$file" ] || fail "$file already exists. Choose another name for the preview."
	AWS_REGION=$(jq -r .region "$work/settings")
	export AWS_REGION
	changes
	if [ ! -s "$work/changes" ]; then
		echo "Nothing to change: the storage is as it was at $time."
		exit
	fi
	jq -c --arg time "$time" '{time: $time, settings: .}' "$work/settings" | cat - "$work/changes" >"$work/preview"
	cp "$work/preview" "$file"
	cat "$work/changes"
	echo
	echo "To return to $time, these changes are needed. Nothing has been changed yet."
	summary "$work/changes"
	echo "The full list is in $file. Check it, above all each DELETE FOREVER, before you apply it."
	;;
apply)
	[ $# = 2 ] || usage
	file=$2
	head -n 1 "$file" >"$work/header" || fail "can't read $file"
	jq -e '.time and .settings.version == 1' "$work/header" >"$work/log" 2>&1 || fail "$file isn't a preview"
	jq .settings "$work/header" >"$work/settings"
	time=$(jq -r .time "$work/header")
	AWS_REGION=$(jq -r .region "$work/settings")
	export AWS_REGION
	tail -n +2 "$file" | LC_ALL=C sort >"$work/previewed"
	changes
	LC_ALL=C sort "$work/changes" | LC_ALL=C comm -23 - "$work/previewed" >"$work/new"
	if [ -s "$work/new" ]; then
		cat "$work/new" >&2
		fail "the storage has changed since the preview, which doesn't list the changes above. Nothing was changed. Check that the stolen key is disabled, then make a new preview."
	fi
	if [ ! -s "$work/changes" ]; then
		echo "Nothing left to change: the storage is as it was at $time."
		exit
	fi
	summary "$work/changes"
	send_markers
	send delete-object 'select(.change != "copy back" and ('"$batched"' | not)) | {Bucket: .bucket, Key: .key}
		+ if .change == "hide" then {} else {VersionId: .version} end
		+ if .change == "DELETE FOREVER" then {BypassGovernanceRetention: true} else {} end'
	# The AWS CLI ends the name at the first ?versionId= in a string, so a file with
	# that in its own name needs the other form.
	send copy-object 'select(.change == "copy back") | {Bucket: .bucket, Key: .key, StorageClass: .class, CopySource:
		(if .key | contains("?versionId=") then {Bucket: .bucket, Key: .key, VersionId: .version}
		else "\(.bucket)/\(.key)?versionId=\(.version)" end)}'
	changes
	if [ -s "$work/changes" ]; then
		cat "$work/changes" >&2
		fail "the storage isn't back to $time: the changes above are still needed. Make a new preview."
	fi
	echo "Done: the storage is as it was at $time."
	;;
*) usage ;;
esac
