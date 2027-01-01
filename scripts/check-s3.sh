#!/usr/bin/env bash
# Runs rustic backup, maintenance and restore over S3 against a local test
# server that has the real Terraform configuration and key policies applied,
# rolls the storage back after an attack with the backup key, and checks the
# other AWS behavior Rusticle relies on. No AWS account: the
# test server is moto, run by s3-test-server.py. docs/research/s3-test-server.md
# explains the results and lists what the test server can't prove.
# Needs the built UI, go, python3, terraform, the AWS CLI, curl, jq, openssl and network access
# to download moto, the AWS provider and rustic.
# Usage: check-s3.sh [section ...]
# shellcheck disable=SC2317 # sections are called by name
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(cd "$(mktemp -d)" && pwd -P)
. "$here/s3-test-server.sh"
cleanup() {
	trap - EXIT
	[ -z "${server:-}" ] || kill "$server" 2>/dev/null || true
	for pid in $(jobs -p); do kill -9 "$pid" 2>/dev/null || true; done
	wait 2>/dev/null || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

### Helpers

check() { # <what> <expected> <actual>
	if [ "$2" = "$3" ]; then echo "ok    $1: $3"; else echo "FAIL  $1: expected $2, got $3"; fi
}
check_that() { # <what> <test arguments>
	local what=$1
	shift
	if [ "$@" ]; then echo "ok    $what ($*)"; else echo "FAIL  $what (not true: $*)"; fi
}
note() { echo "      $*"; }
count() { grep -c . || true; }
exit_code() { # also leaves the command's output in the file "output"
	local code=0
	"$@" >output 2>&1 || code=$?
	cat output >>log
	echo $code
}
says_done() { grep -q '^restore done' "$1" && echo yes || echo no; }
random() { # <seed> <bytes>: repeatable data that can't be compressed
	openssl enc -aes-128-ctr -K "$(printf '%032x' "$1")" -iv 00000000000000000000000000000000 </dev/zero 2>/dev/null | head -c "$2"
}
sha=$(command -v sha256sum || echo shasum -a 256)
# shellcheck disable=SC2086 # splits $sha on purpose
hashes() { (cd "$1" && find . -type f -exec $sha {} + | sort); }
same_files() { cmp -s <(hashes "$1") <(hashes "$2") && echo same || echo different; }
seconds() { python3 -c 'import time; print(time.time())'; }

# The S3 test server is the only AWS these commands can reach.
export AWS_DEFAULT_REGION=eu-north-1 AWS_CONFIG_FILE=/dev/null AWS_SHARED_CREDENTIALS_FILE=/dev/null AWS_PAGER=
as() { # <admin|backup|restore|plan|apply> <command ...>: runs the command with that identity's key
	local id secret token # only a role's key has a token
	read -r id secret token <"$work/keys/$1"
	shift
	[ -z "$token" ] || local -x AWS_SESSION_TOKEN=$token # rustic would send an empty one, which is refused
	AWS_ACCESS_KEY_ID=$id AWS_SECRET_ACCESS_KEY=$secret "$@"
}
s3api() { as "$1" aws s3api "${@:2}"; }
# Nothing from the user's environment or rustic profiles reaches these runs.
rustic() { # <identity> <profile> <rustic arguments ...>: the key reaches rustic only through AWS_* variables
	local id secret
	read -r id secret <"$work/keys/$1"
	env -i "HOME=$work/home" PATH=/usr/bin:/bin RUSTIC_NO_PROGRESS=true RUSTIC_NO_CACHE=true RUSTIC_PASSWORD=test \
		"AWS_ACCESS_KEY_ID=$id" "AWS_SECRET_ACCESS_KEY=$secret" "$work/rustic" -P "$work/profiles/$2" "${@:3}"
}
bucket() { jq -r --arg class "$1" --arg kind "$2" '.repositories[] | select(.class == $class)[$kind]' "$work/settings.json"; }
profile() { # <name> <storage class> <root> [extra lines for [repository.options-cold]]
	local name=$1 class=$2 root=$3
	shift 3
	cat >"$work/profiles/$name.toml" <<-END
		[repository]
		repository = "opendal:s3"
		repo-hot = "opendal:s3"

		[repository.options]
		region = "eu-north-1"
		endpoint = "$endpoint"
		root = "$root"

		[repository.options-hot]
		bucket = "$(bucket "$class" hot)"

		[repository.options-cold]
		bucket = "$(bucket "$class" cold)"
		default_storage_class = "$class"
		$(printf '%s\n' "$@")
	END
}
objects() { # <identity> <bucket> <prefix>: "key size class checksum" for every object
	s3api "$1" list-objects-v2 --bucket "$2" --prefix "$3" --output json |
		jq -r '.Contents[]? | "\(.Key) \(.Size) \(.StorageClass) \(.ChecksumAlgorithm[0]? // "none")"'
}
packs() { awk '$2 > 0 && $1 ~ /data\/..\/[0-9a-f]{64}$/ {sub(/.*\//, "", $1); print $1}' | sort; }
# Requests the test server refused since a line of its log.
refused_since() { tail -n +$(($1 + 1)) "$work/server.log" | grep -cE '" 40[13] ' || true; }
log_lines() { wc -l <"$work/server.log" | tr -d ' '; }

cat >"$work/record" <<'END'
#!/bin/sh
out=$1; shift
printf '%s\n' "$@" >>"$out"
END
chmod +x "$work/record"
pack_list() { # <identity> <profile> <list> <restore arguments>: the packs a restore needs, from a dry run
	local list=$PWD/$3
	: >"$list"
	rustic "$1" "$2" --dry-run --dry-run-warmup --warm-up-batch 100 \
		--warm-up-command "$work/record $list %ids" restore "${@:4}" >>log 2>&1
	sort -o "$list" "$list"
}
thaw() { # <cold bucket> <list>: requests a thaw of each listed pack with the restore key
	while read -r p; do
		s3api restore restore-object --bucket "$1" --key "data/${p:0:2}/$p" \
			--restore-request 'Days=1,GlacierJobParameters={Tier=Bulk}' >>log 2>&1
	done <"$2"
}
read_refusal() { # <identity> <bucket> <key>: the error a read gets, or "readable"
	if s3api "$1" get-object --bucket "$2" --key "$3" /dev/null >output 2>&1; then echo readable; else
		grep -oE 'error occurred \([A-Za-z]+\)' output | sed 's/.*(\(.*\))/\1/' || echo unknown
	fi
}

empty() { # <storage class>: hides everything in its buckets, because the backup key can create a repository only at the top of a bucket
	for kind in hot cold; do as admin aws s3 rm --recursive --quiet "s3://$(bucket "$1" $kind)"; done
}

### Sections

# Rusticle's own connection test with each key. It comes first, because it wants empty buckets.
connection() {
	local cold backup
	cold=$(jq -c '[.repositories[].cold | "arn:aws:s3:::\(.)/*"]' "$work/settings.json")
	backup=$(as admin aws iam list-attached-user-policies --user-name rusticle-backup --query 'AttachedPolicies[0].PolicyArn' --output text)
	as admin aws iam get-policy-version --policy-arn "$backup" --version-id "$(as admin aws iam get-policy \
		--policy-arn "$backup" --query Policy.DefaultVersionId --output text)" --query PolicyVersion.Document --output json >backup.json
	# Keys like the backup key, except that one denied action is allowed in the cold buckets.
	altered() { # <name> <action> <resources>
		jq -c --arg action "$2" --argjson on "$3" 'del(.Statement[] | select(.Effect == "Deny")) |
			.Statement += [{Effect: "Allow", Action: $action, Resource: $on}]' backup.json >policy.json
		as admin aws iam create-user --user-name "$1" >>log
		as admin aws iam put-user-policy --user-name "$1" --policy-name altered --policy-document file://policy.json
		as admin aws iam create-access-key --user-name "$1" --query 'AccessKey.[AccessKeyId,SecretAccessKey]' --output text >"$work/keys/$1"
	}
	altered deletes s3:DeleteObjectVersion "$cold"
	altered thaws s3:RestoreObject "$cold"
	check "Rusticle's connection test accepts the backup key and refuses every other" 0 \
		"$(exit_code env "RUSTICLE_S3_TEST=$work" go -C "$here/.." test -tags s3 -count=1 -run TestConnectionWithRealPolicies -v ./internal/service)"
	grep -E '^ *(---|connection_s3)' output | sed 's/^/      /'
	check "objects, versions and delete markers it left behind" 0 "$(for b in $(jq -r '.settings_bucket, .repositories[].hot, .repositories[].cold' "$work/settings.json"); do
		s3api admin list-object-versions --bucket "$b" --output json | jq -c '(.Versions // []) + (.DeleteMarkers // []) | .[]'
	done | count)"
}

# Rusticle's own backups of a plan, from an empty bucket.
plan() {
	local class hot cold
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do empty "$class"; done
	hot=$(bucket DEEP_ARCHIVE hot) cold=$(bucket DEEP_ARCHIVE cold)
	check "Rusticle creates the repository and backs up twice with the backup key" 0 \
		"$(exit_code env "RUSTICLE_S3_TEST=$work" go -C "$here/.." test -tags s3 -count=1 -run TestBackupWithRealPolicies -v ./internal/service)"
	objects admin "$cold" "" >cold-objects
	objects admin "$hot" "" >hot-objects
	check "snapshots in each bucket" "2 2" "$(grep -c '^snapshots/[0-9a-f]\{64\} ' cold-objects) $(grep -c '^snapshots/[0-9a-f]\{64\} ' hot-objects)"
	check "cold objects in another storage class" 0 "$(awk '$3 != "DEEP_ARCHIVE"' cold-objects | count)"
	check "cold objects without a checksum" 0 "$(awk '$4 == "none"' cold-objects | count)"
	check "hot objects in another storage class" 0 "$(awk '$3 != "STANDARD"' hot-objects | count)"
	check "objects in the classes that no plan uses" 0 "$(for class in GLACIER_IR GLACIER; do for kind in hot cold; do
		objects admin "$(bucket "$class" $kind)" ""
	done; done | count)"
	empty DEEP_ARCHIVE # for the sections that follow
}

# Backup, maintenance and restore in each storage class, each with its own key.
classes() {
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do repository "$class"; done
}
repository() {
	local class=$1 hot cold
	hot=$(bucket "$class" hot) cold=$(bucket "$class" cold)
	profile "$class" "$class" / 'checksum_algorithm = "crc32c"'
	rm -rf src && mkdir -p src/a src/b
	for i in 1 2 3 4 5 6; do random "$i" 1500000 >src/a/$i; random "10$i" 700000 >src/b/$i; done
	random 200 9000000 >src/a/large
	random 300 1000 >src/b/tiny
	start=$(log_lines)
	check "$class: init" 0 "$(exit_code rustic backup "$class" init --set-datapack-size 2MiB)"
	check "$class: first backup" 0 "$(exit_code rustic backup "$class" backup --as-path /source src)"
	random 400 2000000 >src/b/later
	check "$class: second backup" 0 "$(exit_code rustic backup "$class" backup --as-path /source src)"
	check "$class: forget" 0 "$(exit_code rustic backup "$class" forget --keep-last 1)"
	check "$class: prune" 0 "$(exit_code rustic backup "$class" prune --max-unused 0B)"
	check "$class: prune again, deleting what the first marked" 0 "$(exit_code rustic backup "$class" prune --keep-marked 0s --max-unused 0B)"
	check "$class: check" 0 "$(exit_code rustic backup "$class" check)"
	check "$class: requests refused during init, backup and maintenance" 0 "$(refused_since "$start")"

	objects admin "$cold" "" >cold-objects
	objects admin "$hot" "" >hot-objects
	check "$class: cold objects in another storage class" 0 "$(awk -v c="$class" '$3 != c' cold-objects | count)"
	check "$class: cold objects without a checksum" 0 "$(awk '$4 == "none"' cold-objects | count)"
	check_that "$class: cold objects under 128 KB checked" "$(awk '$2 < 131072' cold-objects | count)" -gt 0
	check "$class: hot objects in another storage class" 0 "$(awk '$3 != "STANDARD"' hot-objects | count)"
	check "$class: one snapshot object in each bucket" "1 1" \
		"$(grep -c '^snapshots/[0-9a-f]\{64\} ' cold-objects) $(grep -c '^snapshots/[0-9a-f]\{64\} ' hot-objects)"
	comm -23 <(packs <cold-objects) <(packs <hot-objects) >data-packs # the hot bucket has the tree packs only

	start=$(log_lines)
	pack_list backup "$class" whole latest dry-whole
	check "$class: whole snapshot, backup key: packs missing from the list or listed needlessly" 0 "$(comm -3 data-packs whole | count)"
	pack_list backup "$class" selected "latest:/source" dry-selected --glob /a/3 --glob /b/tiny
	check_that "$class: selected files: fewer packs than the whole snapshot" "$(count <selected)" -lt "$(count <whole)"
	check "$class: requests refused during the dry runs" 0 "$(refused_since "$start")"

	first=$(head -1 selected)
	check "$class: backup key reading a pack" AccessDenied "$(read_refusal backup "$cold" "data/${first:0:2}/$first")"
	# One object of each kind, and names close to config that don't exist.
	for key in $(awk '$2 > 0 && $1 != "config" {split($1, k, "/"); if (!seen[k[1]]++) print $1}' cold-objects) data/config config/x configx; do
		check "$class: backup key reading cold $key" AccessDenied "$(read_refusal backup "$cold" "$key")"
	done
	check "$class: backup key reading cold config" "$([ "$class" = GLACIER_IR ] && echo readable || echo InvalidObjectState)" \
		"$(read_refusal backup "$cold" config)"
	if [ "$class" = GLACIER_IR ]; then
		check "$class: restore key reading a pack" readable "$(read_refusal restore "$cold" "data/${first:0:2}/$first")"
	else
		check "$class: restore key reading a pack before a thaw" InvalidObjectState "$(read_refusal restore "$cold" "data/${first:0:2}/$first")"
		check_that "$class: restore before a thaw fails" "$(exit_code rustic restore "$class" restore latest:/source out-early)" -ne 0
		thaw "$cold" selected
		check "$class: thaw status after a thaw" 'ongoing-request="false"' \
			"$(s3api restore head-object --bucket "$cold" --key "data/${first:0:2}/$first" --query Restore --output text | cut -d, -f1)"
	fi
	mkdir -p want/a want/b && cp src/a/3 want/a/ && cp src/b/tiny want/b/
	check "$class: selected files: restore with only the listed packs thawed" 0 \
		"$(exit_code rustic restore "$class" restore latest:/source out-selected --glob /a/3 --glob /b/tiny)"
	check "$class: and it printed \"restore done\"" yes "$(says_done output)"
	check "$class: selected files: hashes match the source" same "$(same_files want out-selected)"
	[ "$class" = GLACIER_IR ] || thaw "$cold" <(comm -23 whole selected)
	check "$class: whole snapshot: restore" 0 "$(exit_code rustic restore "$class" restore latest:/source out-whole)"
	check "$class: whole snapshot: hashes match the source" same "$(same_files src out-whole)"
	rm -rf src want out-*
}

# Upload checksums, which S3 requires for uploads that Object Lock retains.
checksums() {
	local cold hot
	cold=$(bucket GLACIER cold) hot=$(bucket GLACIER hot)
	random 1 1000 >small
	refused() { [ "$(exit_code "$@")" != 0 ] && echo refused || echo accepted; }
	check "cold upload without a checksum" refused "$(AWS_REQUEST_CHECKSUM_CALCULATION=when_required \
		refused s3api admin put-object --bucket "$cold" --key checksums/none --body small --storage-class GLACIER)"
	check "cold upload with a crc32c checksum" accepted "$(refused s3api admin put-object --bucket "$cold" \
		--key checksums/crc32c --body small --storage-class GLACIER --checksum-algorithm CRC32C)"
	check "hot upload without a checksum" accepted "$(AWS_REQUEST_CHECKSUM_CALCULATION=when_required \
		refused s3api admin put-object --bucket "$hot" --key checksums/none --body small)"
	empty GLACIER
	profile nochecksum GLACIER /
	check_that "rustic without checksum_algorithm fails to create a repository" \
		"$(exit_code rustic backup nochecksum init)" -ne 0

	# A pack far larger than S3's 5 MB minimum part size.
	empty GLACIER
	profile large GLACIER / 'checksum_algorithm = "crc32c"'
	mkdir src && random 2 100000000 >src/file
	rustic backup large init --set-datapack-size 64MiB >>log 2>&1
	start=$(log_lines)
	check "backup with large packs" 0 "$(exit_code rustic backup large backup src)"
	objects admin "$cold" "" >large-objects
	note "largest pack: $(awk '{print $2}' large-objects | sort -n | tail -1) bytes"
	check "multipart uploads started by rustic" 0 "$(tail -n +$((start + 1)) "$work/server.log" | grep -c '?uploads' || true)"
	check "large: cold objects without a checksum or in another class" 0 "$(awk '$4 == "none" || $3 != "GLACIER"' large-objects | count)"
}

# rustic's S3 throttle option, which OpenDAL applies to each bucket separately.
throttle() {
	local cold
	cold=$(bucket GLACIER cold)
	timed_backup() { # <name> <seed> <bytes> <MiB per second> <burst in MiB>: leaves the profile "throttled" behind
		local before start took sent expected ratio
		profile throttled GLACIER / 'checksum_algorithm = "crc32c"' "throttle = \"$4MiB,$5MiB\""
		rm -rf src && mkdir src && random "$2" "$3" >src/file
		before=$(objects admin "$cold" "" | awk '{s += $2} END {print s + 0}')
		start=$(seconds)
		check "$1: backup at $4 MiB/s" 0 "$(exit_code rustic backup throttled backup src)"
		took=$(python3 -c "import time; print(time.time() - $start)")
		sent=$(($(objects admin "$cold" "" | awk '{s += $2} END {print s + 0}') - before))
		# The first burst passes at once; the rest at the set rate.
		expected=$(python3 -c "print(($sent - $5 * 1048576) / ($4 * 1048576))")
		ratio=$(python3 -c "print(round($took / $expected, 2))")
		note "$1: $sent bytes to the cold bucket in $(python3 -c "print(round($took, 1))") s; at the set rate, $(python3 -c "print(round($expected, 1))") s"
		check_that "$1: took 0.95 to 1.25 times as long as the set rate allows" \
			"$(python3 -c "print(int(0.95 <= $ratio <= 1.25))")" = 1
	}
	empty GLACIER
	profile unthrottled GLACIER / 'checksum_algorithm = "crc32c"'
	rustic backup unthrottled init --set-datapack-size 4MiB >>log 2>&1
	for run in 1 2 3; do timed_backup "run $run" "$run" 50331648 4 16; done
	empty GLACIER
	profile tight GLACIER / 'checksum_algorithm = "crc32c"' 'throttle = "4MiB,1MiB"'
	rustic backup tight init --set-datapack-size 4MiB >>log 2>&1
	check_that "a burst smaller than a pack makes the backup fail" "$(exit_code rustic backup tight backup src)" -ne 0
	check "and the error says why" yes "$(grep -q 'burst size is smaller' output && echo yes || echo no)"

	# The spec's pack size limit and burst. 256 times the default growth factor makes
	# 100 MB grow packs as much as 6 TB would.
	grown_repository() { # <init arguments>
		empty GLACIER
		rustic backup unthrottled init --set-datapack-growfactor 8192 "$@" >>log 2>&1
		rm -rf src && mkdir src && random 4 100000000 >src/file
		rustic backup unthrottled backup src >>log 2>&1
	}
	grown_repository --set-datapack-size-limit 32MiB
	timed_backup "grown repository" 5 201326592 8 64
	note "largest object: $(objects admin "$cold" "" | awk '{print $2}' | sort -n | tail -1) bytes"
	# This must fail, or the packs never grew and the check above proves nothing.
	grown_repository
	random 5 201326592 >src/file
	check_that "without the pack size limit, the same backup fails" "$(exit_code rustic backup throttled backup src)" -ne 0
	check "and the error names the burst" yes "$(grep -q 'burst size is smaller' output && echo yes || echo no)"
}

# A backup stopped after rustic saved an index, then pruned, then run again.
interrupted_upload() {
	local total=300000000 hot
	hot=$(bucket GLACIER hot)
	# Throttled so that it can be stopped partway; small chunks reach the 50,000 that make rustic save an index.
	empty GLACIER
	profile interrupted GLACIER / 'checksum_algorithm = "crc32c"' 'throttle = "20MiB,64MiB"'
	profile resumed GLACIER / 'checksum_algorithm = "crc32c"'
	rustic backup interrupted init --set-datapack-size 4MiB --set-chunk-size 2KiB --set-chunk-min-size 1KiB --set-chunk-max-size 8KiB >>log 2>&1
	mkdir src && random 1 $total >src/file
	rustic backup interrupted backup --as-path /source src >>log 2>&1 &
	pid=$! # a subshell, whose child is rustic
	end=$((SECONDS + 120))
	until [ "$(objects admin "$hot" index/ | awk '$2 > 0' | count)" -gt 0 ]; do
		[ $SECONDS -lt $end ] || { echo "FAIL  timed out waiting for an index"; return 1; }
		kill -0 $pid 2>/dev/null || { echo "FAIL  the backup finished before it could be stopped"; return 1; }
	done
	pkill -KILL -P $pid
	wait $pid 2>/dev/null || true
	check "snapshots after SIGKILL" 0 "$(objects admin "$hot" snapshots/ | awk '$2 > 0' | count)"
	indexed=$(rustic backup resumed repoinfo --json 2>>log | jq '[.index.blobs[] | select(.blob_type == "data") | .data_size] | add')
	check_that "some data was indexed, but not all" "$indexed" -lt $total
	note "$indexed of $total bytes are in the saved index"
	for _ in 1 2; do
		check "prune with --keep-pack 30d" 0 "$(exit_code rustic backup resumed prune --keep-pack 30d --keep-marked 0s)"
	done
	uploaded=$(rustic backup resumed backup --json --as-path /source src 2>>log | jq .summary.data_added_files)
	check "the next backup uploads only what was not indexed" $((total - indexed)) "$uploaded"
}

# What the same server stands in for besides S3 storage.
stand_in() {
	local cold alerts snapshots deletions
	cold=$(bucket DEEP_ARCHIVE cold)
	topic() { as admin aws sns list-topics --query "Topics[?ends_with(TopicArn, ':$1')].TopicArn" --output text; }

	# Thaws that take time: each pack becomes readable after its status has been read twice.
	curl -fsS -H 'Content-Type: application/json' -d '{"model_name": "s3::keyrestore", "transition": {"progression": "manual", "times": 2}}' \
		"$endpoint/moto-api/state-manager/set-transition" >>log
	random 1 1000 >pack
	s3api backup put-object --bucket "$cold" --key stand-in/pack --body pack --storage-class DEEP_ARCHIVE --checksum-algorithm CRC32C >>log
	s3api restore restore-object --bucket "$cold" --key stand-in/pack --restore-request 'Days=1,GlacierJobParameters={Tier=Bulk}'
	status() { s3api restore head-object --bucket "$cold" --key stand-in/pack --query Restore --output text | cut -d, -f1; }
	check "thaw status, first read" 'ongoing-request="true"' "$(status)"
	check "thaw status, second read" 'ongoing-request="false"' "$(status)"
	curl -fsS -H 'Content-Type: application/json' -d '{"model_name": "s3::keyrestore", "transition": {"progression": "immediate"}}' \
		"$endpoint/moto-api/state-manager/set-transition" >>log
	check "backup key reading thaw status with HeadObject" refused \
		"$(s3api backup head-object --bucket "$cold" --key stand-in/pack >>log 2>&1 && echo allowed || echo refused)"
	check "a listing reports thaw status" yes "$(s3api backup list-objects-v2 --bucket "$cold" --prefix stand-in/ \
		--optional-object-attributes RestoreStatus --output json | jq -r 'if any(.Contents[]; .RestoreStatus) then "yes" else "no" end')"

	# Storage metrics: AWS publishes these daily; tests put them.
	as admin aws cloudwatch put-metric-data --namespace AWS/S3 --metric-name BucketSizeBytes --unit Bytes --value 123456 \
		--dimensions "BucketName=$cold,StorageType=DeepArchiveStorage"
	check "backup key reading a storage metric" 123456.0 "$(as backup aws cloudwatch get-metric-statistics --namespace AWS/S3 \
		--metric-name BucketSizeBytes --dimensions "Name=BucketName,Value=$cold" Name=StorageType,Value=DeepArchiveStorage \
		--start-time "$(python3 -c 'import datetime as d; print((d.datetime.now(d.UTC) - d.timedelta(days=1)).isoformat())')" \
		--end-time "$(python3 -c 'import datetime as d; print((d.datetime.now(d.UTC) + d.timedelta(hours=1)).isoformat())')" \
		--period 86400 --statistics Maximum --query 'Datapoints[0].Maximum' --output text)"

	# Alarm state: the test server never evaluates alarms, so tests set their state.
	as admin aws cloudwatch set-alarm-state --alarm-name rusticle-missed-backup --state-value ALARM --state-reason test
	check "backup key reading the missed-backup alarm, which starts with its email off" "ALARM False" \
		"$(as backup aws cloudwatch describe-alarms --alarm-names rusticle-missed-backup \
			--query 'MetricAlarms[0].[StateValue,ActionsEnabled]' --output text | tr '\t' ' ')"

	# The test server sends no email, so a queue on each topic receives what the topic sends.
	listen() { # <topic name>: prints the URL of a queue subscribed to the topic
		local url
		url=$(as admin aws sqs create-queue --queue-name "check-$1" --query QueueUrl --output text)
		as admin aws sns subscribe --topic-arn "$(topic "$1")" --protocol sqs --notification-endpoint \
			"$(as admin aws sqs get-queue-attributes --queue-url "$url" --attribute-names QueueArn --query Attributes.QueueArn --output text)" >>log
		echo "$url"
	}
	received() { # <queue URL>: the next message, or nothing
		as admin aws sqs receive-message --queue-url "$1" --wait-time-seconds 5 --output json |
			jq -r '.Messages[0].Body // empty | fromjson | .Message'
	}
	alerts=$(listen rusticle-alerts)
	# Real AWS counts 0 confirmed and 1 pending until the email's link is followed.
	check "email subscriptions the test server counts as confirmed and pending" "0 0" "$(as backup aws sns get-topic-attributes \
		--topic-arn "$(topic rusticle-alerts)" --query 'Attributes.[SubscriptionsConfirmed,SubscriptionsPending]' --output text | tr '\t' ' ')"
	as backup aws sns publish --topic-arn "$(topic rusticle-alerts)" --subject 'Rusticle test' --message 'check-s3 alert' >>log
	check "an alert published with the backup key arrives" 'check-s3 alert' "$(received "$alerts")"

	# The events the missed-backup and mass-deletion alarms count.
	snapshots=$(listen rusticle-new-snapshots) deletions=$(listen rusticle-delete-markers)
	s3api backup put-object --bucket "$cold" --key snapshots/check-s3 --body pack --storage-class DEEP_ARCHIVE --checksum-algorithm CRC32C >>log
	check "a new object under snapshots/ is announced" ObjectCreated:Put "$(received "$snapshots" | jq -r '.Records[0].eventName')"
	s3api backup delete-object --bucket "$cold" --key snapshots/check-s3 >>log
	# AWS announces a delete marker; moto announces ObjectRemoved:Delete, which the topic doesn't subscribe to.
	check "delete markers the test server announces" 0 "$(received "$deletions" | count)"
	check "a deletion announced as a new snapshot" 0 "$(received "$snapshots" | count)"
}

# Follows docs/restore-without-rusticle.md for each storage class: runs its
# commands as written, with the <placeholders> filled in.
guide() {
	local class
	transition() { # <progression>: how long the test server's thaws take
		curl -fsS -H 'Content-Type: application/json' -d "{\"model_name\": \"s3::keyrestore\", \"transition\": $1}" \
			"$endpoint/moto-api/state-manager/set-transition" >>log
	}
	transition '{"progression": "manual", "times": 2}'
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do follow_guide "$class"; done
	transition '{"progression": "immediate"}'
}
commands() { # <kinds>: the guide's commands from the code blocks of these kinds
	awk -v kinds="$1" '/^```/ { on = !on && $0 ~ "^```(" kinds ")$"; next } on' "$here/../docs/restore-without-rusticle.md" |
		sed "s|<region>|$AWS_DEFAULT_REGION|; s|<hot bucket>|$hot|; s|<cold bucket>|$cold|; s|<snapshot ID>|${snapshot:-}|; s|<access key ID>|${id:-}|"
}
follow_guide() {
	local class=$1 hot cold snapshot id start kinds='sh|sh archived'
	hot=$(bucket "$class" hot) cold=$(bucket "$class" cold)
	profile guide "$class" / 'checksum_algorithm = "crc32c"'
	mkdir -p "$class/src/a" && cp "$here/thaw.sh" "$class/" && cd "$class"
	for i in 1 2 3 4 5 6; do random "50$i" 3000000 >src/a/$i; done
	empty "$class"
	rustic backup guide init --set-datapack-size 2MiB >>log 2>&1
	snapshot=$(rustic backup guide backup --json --as-path /source src 2>>log | jq -r .id)

	commands 'sh admin' | grep create-access-key >create.sh
	as admin bash -e create.sh >key.json
	id=$(jq -r .AccessKey.AccessKeyId key.json)
	printf '%s\n' "$id" "$(jq -r .AccessKey.SecretAccessKey key.json)" test >answers
	[ "$class" != GLACIER_IR ] || kinds=sh # the guide says to skip the thaw
	commands "$kinds" >guide.sh
	start=$(log_lines)
	check "$class: the guide's commands" 0 "$(exit_code env -i "HOME=$PWD" "PATH=$work:$PATH" "AWS_ENDPOINT_URL=$endpoint" \
		AWS_CONFIG_FILE=/dev/null THAW_POLL_SECONDS=1 bash -e guide.sh <answers)"
	check "$class: and the restore printed \"restore done\"" yes "$(says_done output)"
	check "$class: the restored files match the source" same "$(same_files src restored/source)"
	requests() { tail -n +$((start + 1)) "$work/server.log" | grep -c 'POST [^ ]*?restore' || true; }
	if [ "$class" = GLACIER_IR ]; then
		check "$class: thaws requested" 0 "$(requests)"
	else
		check_that "$class: packs listed" "$(count <packs.txt)" -gt 0
		check "$class: thaws requested, one for each pack" "$(count <packs.txt)" "$(requests)"
		check "$class: thaw script run again" 0 "$(exit_code as restore sh thaw.sh "$cold" packs.txt)"
		check "$class: thaws requested in total" "$(count <packs.txt)" "$(requests)"
	fi
	commands 'sh admin' | grep delete-access-key >delete.sh
	as admin bash -e delete.sh >>log
	check "$class: restore keys left with that ID" 0 "$(as admin aws iam list-access-keys --user-name rusticle-restore --output text | grep -c "$id" || true)"
	cd ..
}

# The attack drill: deletes and overwrites everything with the backup key, then
# runs the commands in docs/guides/roll-back-tampered-storage.md as written.
drill() {
	local class kind b key locked time id secret settings buckets marker='remove delete marker'
	settings=$(jq -r .settings_bucket "$work/settings.json")
	buckets=$(jq -r '(.repositories[] | .hot, .cold), .settings_bucket' "$work/settings.json")
	steps() { # <kind>: the guide's commands from the code blocks of this kind
		awk -v start="\`\`\`sh $1" '/^```/ { on = $0 == start; next } on' "$here/../docs/guides/roll-back-tampered-storage.md" |
			sed "s|<Rusticle folder>/terraform|$work/terraform|; s|<Rusticle folder>|$here/..|; s|<time>|$time|; s|<access key ID>|$id|"
	}
	versions() { # every version and delete marker, as "<kind> <bucket> <ID> <key>"
		for b in $buckets; do
			s3api admin list-object-versions --bucket "$b" --output json | jq -r --arg b "$b" '
				(.Versions[]? | "version \($b) \(.VersionId) \(.Key | @json)"), (.DeleteMarkers[]? | "marker \($b) \(.VersionId) \(.Key | @json)")'
		done | sort
	}
	files() { # every current file with its contents' hash
		for b in $buckets; do
			s3api admin list-objects-v2 --bucket "$b" --output json | jq -r --arg b "$b" '.Contents[]? | "\($b) \(.Key | @json) \(.Size) \(.ETag) \(.StorageClass)"'
		done | sort
	}
	cached_rustic() { # <identity> <class> <command ...>: runs it where rustic uses a cache and finds the repository
		cp "$work/profiles/$2.toml" rustic.toml
		as "$1" env -u RUSTIC_NO_CACHE "HOME=$work/home" "XDG_CACHE_HOME=$work/cache" "PATH=$work:$PATH" RUSTIC_PASSWORD=test RUSTIC_NO_PROGRESS=true "${@:3}"
	}

	read -r id secret <"$work/keys/backup"
	upload() { # <bucket> <class> <path>: much faster than starting the AWS CLI each time
		curl -fsS --aws-sigv4 aws:amz:eu-north-1:s3 --user "$id:$secret" -X PUT --data-binary @junk -H "x-amz-storage-class: $2" \
			-H "Content-MD5: $(openssl md5 -binary junk | base64)" "$endpoint/$1/$3" >>log
	}

	mkdir -p src/a && random 600 1000 >junk
	for i in 1 2 3; do random "60$i" 3000000 >src/a/$i; done
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do
		profile "$class" "$class" / 'checksum_algorithm = "crc32c"'
		empty "$class"
		sleep 1 # so that few files are deleted and written in the same second, which the preview looks up one by one
		rustic backup "$class" init --set-datapack-size 2MiB >>log 2>&1
		rustic backup "$class" backup --as-path /source src >>log 2>&1
	done
	# Names that could trip a script, in a bucket whose files are copied back and one
	# where versions are deleted. The test server can't store a name with a line break.
	jq -nac '" a", "b\tc", "d\u0027\"$(e)", "f\\n", "file://junk", "-g", "h+%20&?#é日", "i?versionId=j" | "drill/\(.)", .' >names
	put_names() { # <identity> <file>
		while read -r key; do
			s3api "$1" put-object --body "$2" --cli-input-json "{\"Bucket\": \"$settings\", \"Key\": $key}"
			s3api "$1" put-object --body "$2" --cli-input-json "{\"Bucket\": \"$(bucket GLACIER cold)\", \"Key\": $key, \"StorageClass\": \"GLACIER\"}"
		done <names >>log
	}
	put_names backup src/a/1
	printf 'settings copy' >copy
	for key in settings archived-again zz-after-many-versions; do s3api backup put-object --bucket "$settings" --key "$key" --body copy >>log; done
	check "a listing with rustic's cache, before the attack" 0 "$(exit_code cached_rustic backup GLACIER rustic snapshots)"
	# Files written and deleted within a second, some of them written again.
	b=$(bucket GLACIER hot)
	for i in 1 2 3 4 5 6; do
		upload "$b" STANDARD "drill/tie-$i"
		curl -fsS --aws-sigv4 aws:amz:eu-north-1:s3 --user "$id:$secret" -X DELETE "$endpoint/$b/drill/tie-$i" >>log
		[ $((i % 2)) = 0 ] || upload "$b" STANDARD "drill/tie-$i"
	done
	files >files-before
	time=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	sleep 1 # so that every later change falls in a later second

	# The attack. In Instant Retrieval everything is deleted, in Deep Archive
	# everything is overwritten, and in Flexible Retrieval both.
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do
		for kind in hot cold; do
			b=$(bucket "$class" $kind)
			objects backup "$b" "" | awk '$1 ~ /^(config$|(data|index|keys|snapshots)\/)/ {print $1}' >keys
			check_that "$class: files in the $kind bucket to attack" "$(count <keys)" -gt 5
			if [ "$class" != GLACIER_IR ]; then
				while read -r key; do upload "$b" "$([ $kind = hot ] && echo STANDARD || echo "$class")" "$key"; done <keys
			fi
			[ "$class" = DEEP_ARCHIVE ] || as backup aws s3 rm --recursive --quiet "s3://$b"
			upload "$b" "$([ $kind = hot ] && echo STANDARD || echo "$class")" "snapshots/$(printf '%064d' 0)"
		done
	done
	put_names backup junk
	random 700 1000 >junk
	for i in 1 2 3 4 5 6; do upload "$(bucket GLACIER hot)" STANDARD "drill/tie-$i"; done
	# More versions than one page of a listing holds, in front of another overwritten file.
	upload "$settings" STANDARD "settings?n=[1-1100]"
	upload "$settings" STANDARD zz-after-many-versions
	# The same contents, but unreadable without a thaw. AWS refuses the backup key
	# this unless the policy is older than that rule, so the admin key stands in.
	s3api admin put-object --bucket "$settings" --key archived-again --body copy --storage-class DEEP_ARCHIVE >>log
	# The test server drops the contents of names that end in /, so rustic's empty folder markers stay as they were.
	check "files with contents that survived the attack" 0 "$(comm -12 files-before <(files) | grep -vc ' 0 "d41d8cd9' || true)"
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do
		check_that "$class: check fails after the attack" "$(exit_code cached_rustic backup "$class" rustic check)" -ne 0
	done

	steps disable >disable.sh
	as admin bash -e disable.sh
	check "the stolen key, once disabled" AccessDenied "$(read_refusal backup "$settings" settings)"

	versions >versions-before
	steps preview >preview.sh
	check "the guide's preview, in another time zone" 0 "$(exit_code as admin env TZ=Asia/Tokyo LC_ALL=C bash -e preview.sh)"
	check "changes the preview shows but doesn't save, or saves but doesn't show" 0 "$(comm -3 <(grep '^{' output | sort) <(tail -n +2 preview.txt | sort) | count)"
	check "versions and markers changed by the preview" 0 "$(comm -3 versions-before <(versions) | count)"
	previewed() { # <change> <kind>: the versions it covers, as versions() prints them
		jq -r --arg change "$1" --arg kind "$2" 'select(.change == $change) | "\($kind) \(.bucket) \(.version) \(.key | @json)"' preview.txt | sort
	}
	check_that "versions previewed as deleted forever" "$(previewed 'DELETE FOREVER' version | count)" -gt 20
	check "of those, outside the cold buckets" 0 "$(previewed 'DELETE FOREVER' version | grep -vc '^version [^ ]*-cold ' || true)"
	check_that "files whose order within a second the preview looked up" "$(grep -c 'versions.*prefix=drill/tie-[^ ]*version-id-marker\|versions.*version-id-marker[^ ]*prefix=drill/tie-' "$work/server.log")" -gt 0
	check "buckets with changes" 7 "$(jq -r '.bucket // empty' preview.txt | sort -u | count)"

	steps apply >apply.sh
	check_that "applying it with the restore key fails" "$(exit_code as restore bash -e apply.sh)" -ne 0
	check "versions and markers changed by that" 0 "$(comm -3 versions-before <(versions) | count)"
	locked=$(previewed 'DELETE FOREVER' version | head -1) # as versions() prints it
	check "deleting a locked version without bypassing the lock" refused "$(s3api admin delete-object --bucket "$(echo "$locked" | cut -d ' ' -f 2)" \
		--version-id "$(echo "$locked" | cut -d ' ' -f 3)" --key "$(echo "$locked" | cut -d ' ' -f 4- | jq -r .)" >>log 2>&1 && echo deleted || echo refused)"
	check "the guide's rollback" 0 "$(exit_code as admin bash -e apply.sh)"
	versions >versions-after
	check "versions permanently deleted but not previewed, or previewed but not deleted" 0 \
		"$(comm -3 <(comm -23 versions-before versions-after | grep '^version') <(previewed 'DELETE FOREVER' version) | count)"
	check "delete markers removed but not previewed, or previewed but not removed" 0 \
		"$(comm -3 <(comm -23 versions-before versions-after | grep '^marker') <(previewed "$marker" marker) | count)"
	check "files that differ from before the attack" 0 "$(comm -3 files-before <(files) | count)"
	check "the rollback once more" 0 "$(exit_code as admin bash -e apply.sh)"
	check "versions and markers changed by that" 0 "$(comm -3 versions-after <(versions) | count)"

	steps replace >replace.sh
	as admin bash -e replace.sh >key.json
	jq -r '.AccessKey | "\(.AccessKeyId) \(.SecretAccessKey)"' key.json >"$work/keys/backup"
	check "backup keys left with the stolen one's ID" 0 "$(as admin aws iam list-access-keys --user-name rusticle-backup --output text | grep -c "$id" || true)"
	steps cache >cache.sh
	steps check >check.sh
	check "rustic's cache before it is cleared" kept "$([ -d "$work/cache/rustic" ] && echo kept || echo gone)"
	cached_rustic restore GLACIER bash -e cache.sh
	check "rustic's cache" gone "$([ -d "$work/cache/rustic" ] && echo kept || echo gone)"
	for class in GLACIER_IR GLACIER DEEP_ARCHIVE; do
		check "$class: the guide's check" 0 "$(exit_code cached_rustic restore "$class" bash -e check.sh)"
		if [ "$class" != GLACIER_IR ]; then
			pack_list restore "$class" whole latest dry
			thaw "$(bucket "$class" cold)" whole
		fi
		check "$class: restore" 0 "$(exit_code rustic restore "$class" restore latest:/source "out-$class")"
		check "$class: the restored files match the source" same "$(same_files src "out-$class")"
		check "$class: a new backup with the new key" 0 "$(exit_code rustic backup "$class" backup --as-path /source src)"
	done
}

# Moving the state to S3 and planning and applying with the pipeline's roles, as
# docs/guides/remote-state-and-pipeline.md describes.
remote_state() {
	local tf=$PWD/terraform account=123456789012 hot settings
	hot=$(bucket GLACIER hot) settings=$(jq -r .settings_bucket "$work/settings.json")
	cp -R "$work/terraform" "$tf"
	# These runs use a named identity's key instead of the provider's fixed one.
	sed -e /access_key/d -e /secret_key/d "$work/terraform/test_server_override.tf" >"$tf/test_server_override.tf"
	cp "$tf/test_server_override.tf" "$tf/pipeline/"
	# Keeps the statements removed above from showing up as changes.
	cat >>"$tf/test_server_override.tf" <<-END
		resource "aws_s3_bucket_policy" "settings" {
		  count = 0
		}
		resource "aws_iam_policy" "backup" {
		  lifecycle {
		    ignore_changes = [policy]
		  }
		}
	END
	cat >"$tf/modules/repository/test_server_override.tf" <<-END
		resource "aws_s3_bucket_policy" "this" {
		  for_each = {}
		}
	END
	export TF_VAR_region=eu-north-1 TF_IN_AUTOMATION=1

	as admin terraform -chdir="$tf/pipeline" init -input=false >>log
	as admin terraform -chdir="$tf/pipeline" apply -auto-approve -input=false -var 'github_subject_prefix=repo:example@1/rusticle@2' >>log
	state=$(as admin terraform -chdir="$tf/pipeline" output -raw state_bucket)
	# As above, statements the test server can't evaluate are removed.
	s3api admin delete-bucket-policy --bucket "$state"
	for who in plan apply; do
		as admin aws iam get-role-policy --role-name "pipeline-rusticle-$who" --policy-name pipeline --query PolicyDocument --output json >policy.json
		note "$who role: removed $(jq -r '[.Statement[] | select(.Condition) | .Sid] | join(", ")' policy.json)"
		# moto calls what s3:ListBucket allows on HEAD requests s3:HeadBucket, which isn't an AWS permission.
		jq -c '.Statement |= map(select(.Condition | not) | if .Action | index("s3:ListBucket") then .Action += ["s3:HeadBucket"] else . end)' \
			policy.json >stripped.json
		as admin aws iam put-role-policy --role-name "pipeline-rusticle-$who" --policy-name pipeline --policy-document file://stripped.json
	done
	export TF_VAR_alert_email=alerts@example.com

	init() { # <identity> <arguments>: path-style addresses are only for the test server
		as "$1" terraform -chdir="$tf" init -input=false -backend-config="bucket=$state" -backend-config=region=eu-north-1 \
			-backend-config=use_path_style=true "${@:2}"
	}
	plan() { exit_code as "$1" terraform -chdir="$tf" plan -input=false -detailed-exitcode "${@:2}"; }
	# moto drops the tags a bucket is created with, so they are applied again.
	as admin terraform -chdir="$tf" apply -auto-approve -input=false >>log
	check "before the move: nothing to change" 0 "$(plan admin)"
	before=$(as admin terraform -chdir="$tf" state list)
	cp "$tf/pipeline/examples/backend.tf" "$tf/"
	check "moving the state to S3" 0 "$(exit_code init admin -migrate-state -force-copy)"
	check "after the move: nothing to change" 0 "$(plan admin)"
	check "after the move: all resources still in the state" yes "$([ "$(as admin terraform -chdir="$tf" state list)" = "$before" ] && echo yes || echo no)"
	check "after the move: resources left in the local state file" 0 "$(jq -s '[.[].resources[]?] | length' "$tf/terraform.tfstate")"

	# GitHub's token stands in: the test server doesn't check it, or the role's trust policy.
	role() { # <plan|apply>: signs in as the role and saves its key
		as admin aws sts assume-role-with-web-identity --role-arn "arn:aws:iam::$account:role/pipeline-rusticle-$1" --role-session-name check \
			--web-identity-token token --query 'Credentials.[AccessKeyId,SecretAccessKey,SessionToken]' --output text >"$work/keys/$1"
	}
	role plan
	role apply
	start=$(log_lines)
	# A fresh checkout, as in GitHub Actions.
	rm -rf "$tf/.terraform" "$tf"/terraform.tfstate*
	check "plan role: init" 0 "$(exit_code init plan)"
	check "plan role: no changes" 0 "$(plan plan)"
	check "plan role: a change, saved" 2 "$(plan plan -var recovery_window_days=60 -out=tfplan)"
	check "plan role: requests refused" 0 "$(refused_since "$start")"
	start=$(log_lines)
	check "apply role: applying the saved plan" 0 "$(exit_code as apply terraform -chdir="$tf" apply -input=false tfplan)"
	check "apply role: requests refused" 0 "$(refused_since "$start")"
	check "after applying: nothing to change" 0 "$(plan plan -var recovery_window_days=60)"
	check_that "the same plan can't be applied twice" "$(exit_code as apply terraform -chdir="$tf" apply -input=false tfplan)" -ne 0

	echo '{"ID": "someone-else", "Operation": "test"}' >lock
	s3api admin put-object --bucket "$state" --key rusticle.tfstate.tflock --body lock >>log
	check_that "a locked state refuses a plan" "$(plan plan)" -ne 0
	check "and the error says why" yes "$(grep -q 'Error acquiring the state lock' output && echo yes || echo no)"
	s3api admin delete-object --bucket "$state" --key rusticle.tfstate.tflock >>log

	s3api admin put-object --bucket "$hot" --key pipeline/x --body lock >>log
	s3api admin put-object --bucket "$settings" --key pipeline/x --body lock >>log
	for who in plan apply; do
		for b in "$hot" "$settings"; do
			check "$who role reading an object in $b" AccessDenied "$(read_refusal $who "$b" pipeline/x)"
		done
		check "$who role reading the state" readable "$(read_refusal $who "$state" rusticle.tfstate)"
		check_that "$who role deleting a backup file is refused" "$(exit_code s3api $who delete-object --bucket "$hot" --key pipeline/x)" -ne 0
	done
	check_that "plan role writing the state is refused" \
		"$(exit_code s3api plan put-object --bucket "$state" --key rusticle.tfstate --body lock)" -ne 0

	rm "$tf/backend.tf"
	check "moving the state back" 0 "$(exit_code as admin terraform -chdir="$tf" init -input=false -migrate-state -force-copy)"
	check "after moving back: nothing to change" 0 "$(plan admin -var recovery_window_days=60)"
}

### Start the test server and apply the Terraform configuration to it

all="connection plan classes checksums throttle interrupted_upload stand_in guide drill remote_state"
[ $# -gt 0 ] || eval "set -- $all"
platform=$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
"$here/fetch-rustic.sh" "$platform" "$work/rustic"
mkdir "$work/home" "$work/keys" "$work/profiles"
start_test_server
echo "$("$work/rustic" --version) on $platform; test server: moto $("$work/venv/bin/python" -c 'import moto; print(moto.__version__)')"
export AWS_ENDPOINT_URL=$endpoint
echo test test >"$work/keys/admin" # accepted until the server starts checking keys

# Downloads the AWS provider once, although several folders use it.
[ -n "${TF_PLUGIN_CACHE_DIR:-}" ] || { export TF_PLUGIN_CACHE_DIR=$work/plugins && mkdir "$TF_PLUGIN_CACHE_DIR"; }
copy_terraform "$work/terraform"
# The provider waits 55 seconds after it writes lifecycle rules, and moto never
# acts on them. Only these sections read them, so the others run without.
case " $* " in
*" connection "* | *" plan "* | *" remote_state "*) ;;
*)
	cat >"$work/terraform/no_lifecycle_override.tf" <<-END
		resource "aws_s3_bucket_lifecycle_configuration" "settings" {
		  count = 0
		}
	END
	cat >"$work/terraform/modules/repository/no_lifecycle_override.tf" <<-END
		resource "aws_s3_bucket_lifecycle_configuration" "this" {
		  for_each = {}
		}
	END
	;;
esac
terraform -chdir="$work/terraform" init -input=false >/dev/null
env -u AWS_ENDPOINT_URL terraform -chdir="$work/terraform" apply -auto-approve -input=false -var region=eu-north-1 -var alert_email=alerts@example.com >"$work/apply.log" 2>&1 ||
	{ tail -n 30 "$work/apply.log"; echo "terraform apply failed" >&2; exit 1; }
terraform -chdir="$work/terraform" output -raw settings_block >"$work/settings.json"

# The admin key stays all-powerful; the others are created as the Terraform output says.
key() { as admin aws iam create-access-key --user-name "$1" --query 'AccessKey.[AccessKeyId,SecretAccessKey]' --output text; }
as admin aws iam create-user --user-name check-s3-admin >/dev/null
as admin aws iam put-user-policy --user-name check-s3-admin --policy-name all \
	--policy-document '{"Version": "2012-10-17", "Statement": [{"Effect": "Allow", "Action": "*", "Resource": "*"}]}'
key rusticle-backup >"$work/keys/backup"
key rusticle-restore >"$work/keys/restore"
key check-s3-admin >"$work/keys/admin.new" && mv "$work/keys/admin.new" "$work/keys/admin"

# moto ignores most policy conditions, which would make each statement with
# one apply to every request. Those statements are removed and listed here.
echo "Statements removed because the test server can't evaluate their conditions:"
cd "$work"
for arn in $(as admin aws iam list-policies --scope Local --query 'Policies[].Arn' --output text); do
	version=$(as admin aws iam get-policy --policy-arn "$arn" --query Policy.DefaultVersionId --output text)
	as admin aws iam get-policy-version --policy-arn "$arn" --version-id "$version" --query PolicyVersion.Document --output json >policy.json
	jq -r --arg name "${arn##*/}" '.Statement[] | select(.Condition) | "  \($name): \(.Sid)"' policy.json
	if jq -e 'any(.Statement[]; .Condition)' policy.json >/dev/null; then
		jq -c '.Statement |= map(select(.Condition | not))' policy.json >stripped.json
		as admin aws iam create-policy-version --policy-arn "$arn" --policy-document file://stripped.json --set-as-default >/dev/null
	fi
done
rm -f policy.json stripped.json
for b in $(as admin aws s3api list-buckets --query 'Buckets[].Name' --output text); do
	if as admin aws s3api get-bucket-policy --bucket "$b" --query Policy --output text >policy.json 2>/dev/null; then
		jq -r --arg name "$b" '.Statement[] | select(.Condition) | "  \($name): \(.Sid)"' policy.json
		jq -c '.Statement |= map(select(.Condition | not))' policy.json >stripped.json
		if [ "$(jq '.Statement | length' stripped.json)" = 0 ]; then
			as admin aws s3api delete-bucket-policy --bucket "$b"
		else
			as admin aws s3api put-bucket-policy --bucket "$b" --policy file://stripped.json
		fi
	fi
done
rm -f policy.json stripped.json
# From here on, every S3 request is checked against its key's policies.
curl -fsS -H 'Content-Type: text/plain' --data-binary 0 "$endpoint/moto-api/reset-auth" >/dev/null

### Run the sections one after another, as they share the server

failed=0
for section in "$@"; do
	printf '\n== %s\n' "$section"
	mkdir "$work/$section"
	(
		trap - EXIT
		cd "$work/$section"
		$section >result 2>errors # a failing command ends the section here, because of set -e
		echo finished >>result
	) || true
	sed '/^finished$/d' "$work/$section/result"
	# A section that stopped early must not look like a pass.
	if ! grep -q '^finished$' "$work/$section/result"; then
		echo "FAIL  stopped early"
		tail -n 20 "$work/$section/errors" "$work/$section/log" 2>/dev/null | sed "s|$work|WORK|g"
	fi
	if ! grep -q '^finished$' "$work/$section/result" || grep -q '^FAIL' "$work/$section/result"; then failed=1; fi
done
[ $failed = 0 ] && printf '\nAll checks passed.\n' || printf '\nSome checks FAILED.\n'
exit $failed
