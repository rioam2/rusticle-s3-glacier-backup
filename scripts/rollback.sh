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

	[(.Versions // [])[], ((.DeleteMarkers // [])[] | .marker = true)]
	| group_by(.Key)[]
	# Newest first. S3 lists versions of the same second in that order already.
	| (reverse | sort_by([.IsLatest, (.LastModified | utc)]) | reverse) as $all
	| [$all[] | select(.LastModified[:19] <= $time[:19])] as $then
	| $then[0] as $old
	| if $all[0] == $old then empty # nothing happened since
	elif $old and any($then[]; .LastModified == $old.LastModified and .marker != $old.marker) then
		error("\($old.Key | tojson) was written and deleted in the same second, \($old.LastModified), so its state then is unknown. Choose an earlier time.")
	elif $old == null or $old.marker then
		$all[0] | select(.marker | not) | entry("hide")
	else
		# An identical upload sent again is as good as the old version, so what is
		# under it stays. shortcut: a copy of a file that was uploaded in parts gets
		# another ETag, so it would be copied each time; rustic never does that.
		first($all | to_entries[] | select(.value | .ETag == $old.ETag and .Size == $old.Size and (.marker | not))) as {key: $n, value: $keep}
		| $all[:$n] as $over
		| ($over[] | select(.marker) | entry("remove delete marker")),
		if $kind == "cold" then $over[] | select(.marker | not) | entry("DELETE FOREVER") + {uncovers: $keep.VersionId}
		elif any($over[]; .marker | not) then $keep | entry("copy back")
		else empty end
	end'

changes() { # writes every change that is still needed to the file "changes"
	jq -r '(.repositories[] | "hot \(.hot)", "cold \(.cold)"), "settings \(.settings_bucket)"' "$work/settings" >"$work/buckets"
	: >"$work/changes"
	while read -r kind bucket; do
		# The AWS CLI reads every page of the list.
		aws s3api list-object-versions --bucket "$bucket" --output json >"$work/versions" </dev/null ||
			fail "can't list the versions in $bucket"
		jq -ac --arg kind "$kind" --arg bucket "$bucket" --arg time "$time" "$selection" "$work/versions" >>"$work/changes" ||
			fail "can't tell how to roll back $bucket. Nothing was changed."
	done <"$work/buckets"
}
summary() { jq -r .change "$1" | sort | uniq -c; }

send() { # <AWS command> <jq filter that turns a change into its request>
	jq -ac "$2" "$work/changes" >"$work/requests"
	[ -s "$work/requests" ] || return 0
	# Several at once. The first refusal stops the rest.
	# shellcheck disable=SC2016 # expanded by the inner shell
	tr '\n' '\0' <"$work/requests" | xargs -0 -n 1 -P 8 sh -c '
		aws s3api "$0" --cli-input-json "$1" >/dev/null || { echo "AWS refused $0 $1" >&2; exit 255; }' "$1" ||
		fail "stopped partway. Fix the cause, then run this again with the same preview to do the rest."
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
	send delete-object 'select(.change != "copy back") | {Bucket: .bucket, Key: .key}
		+ if .change == "hide" then {} else {VersionId: .version} end
		+ if .change == "DELETE FOREVER" then {BypassGovernanceRetention: true} else {} end'
	send copy-object 'select(.change == "copy back") | {Bucket: .bucket, Key: .key, CopySource: "\(.bucket)/\(.key)?versionId=\(.version)"}'
	changes
	if [ -s "$work/changes" ]; then
		cat "$work/changes" >&2
		fail "the storage isn't back to $time: the changes above are still needed. Make a new preview."
	fi
	echo "Done: the storage is as it was at $time."
	;;
*) usage ;;
esac
