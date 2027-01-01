#!/bin/sh
# Proves what the backup and restore identities can and can't do, using AWS's
# policy simulator. Run it after terraform apply, with AWS admin credentials
# and jq. The simulator checks identity policies only: bucket policies and
# Object Lock aren't covered.
# Usage: simulate-policies.sh
set -eu

block=$(terraform -chdir="$(dirname "$0")/../terraform" output -raw settings_block)
users=$(terraform -chdir="$(dirname "$0")/../terraform" output -json user_names)
account=$(aws sts get-caller-identity --query Account --output text)
region=$(echo "$block" | jq -r .region)
settings=$(echo "$block" | jq -r .settings_bucket)
backup="arn:aws:iam::$account:user/$(echo "$users" | jq -r .backup)"
restore="arn:aws:iam::$account:user/$(echo "$users" | jq -r .restore)"
topic="arn:aws:sns:$region:$account:rusticle-alerts"
failures=0

# check <user ARN> <allowed|denied> <action> <resource ARN> [storage class sent with the upload]
# Shell functions share variables with their caller, so these names must not
# clash with the loops below.
check() {
	user=$1 want=$2 action=$3 resource=$4 sent=${5:-}
	set --
	if [ -n "$sent" ]; then
		set -- --context-entries "ContextKeyName=s3:x-amz-storage-class,ContextKeyValues=$sent,ContextKeyType=string"
	fi
	got=$(aws iam simulate-principal-policy --policy-source-arn "$user" --action-names "$action" \
		--resource-arns "$resource" "$@" --query 'EvaluationResults[0].EvalDecision' --output text </dev/null)
	[ "$got" = allowed ] && result=allowed || result=denied
	if [ "$result" = "$want" ]; then
		echo "ok    ${user##*/} $action $resource $sent -> $got"
	else
		echo "FAIL  ${user##*/} $action $resource $sent: expected $want, got $got" >&2
		failures=$((failures + 1))
	fi
}

# Hot files and the settings copy must stay readable without a thaw.
check_standard_only() { # <object ARN>
	check "$backup" allowed s3:PutObject "$1" STANDARD
	for c in STANDARD_IA GLACIER_IR GLACIER DEEP_ARCHIVE; do
		check "$backup" denied s3:PutObject "$1" "$c"
	done
}

echo "$block" | jq -r '.repositories[] | "\(.class) \(.hot) \(.cold)"' | {
	while read -r class hot cold; do
		# Backup identity: adds and hides data, reads hot metadata and bucket settings.
		for b in "$hot" "$cold"; do
			for a in s3:ListBucket s3:ListBucketVersions s3:GetLifecycleConfiguration; do
				check "$backup" allowed "$a" "arn:aws:s3:::$b"
			done
			for a in s3:PutBucketPolicy s3:DeleteBucketPolicy s3:PutBucketVersioning s3:PutLifecycleConfiguration \
				s3:PutBucketObjectLockConfiguration s3:PutBucketNotification; do
				check "$backup" denied "$a" "arn:aws:s3:::$b"
			done
			for a in s3:PutObject s3:DeleteObject s3:AbortMultipartUpload; do
				check "$backup" allowed "$a" "arn:aws:s3:::$b/data/x"
			done
			check "$backup" denied s3:DeleteObjectVersion "arn:aws:s3:::$b/data/x"
		done
		check "$backup" allowed s3:GetObject "arn:aws:s3:::$hot/snapshots/x"
		check_standard_only "arn:aws:s3:::$hot/data/x"
		check "$backup" allowed s3:GetBucketObjectLockConfiguration "arn:aws:s3:::$cold"
		[ "$class" = DEEP_ARCHIVE ] && other=GLACIER || other=DEEP_ARCHIVE
		check "$backup" allowed s3:PutObject "arn:aws:s3:::$cold/data/x" "$class"
		check "$backup" denied s3:PutObject "arn:aws:s3:::$cold/data/x" STANDARD
		check "$backup" denied s3:PutObject "arn:aws:s3:::$cold/data/x" "$other"
		# config is the one cold object it may read, because rustic init checks for it.
		check "$backup" allowed s3:GetObject "arn:aws:s3:::$cold/config"
		for k in data/x index/x keys/x snapshots/x data/config config/x configx; do
			check "$backup" denied s3:GetObject "arn:aws:s3:::$cold/$k"
		done
		for a in s3:RestoreObject s3:PutObjectRetention s3:BypassGovernanceRetention; do
			check "$backup" denied "$a" "arn:aws:s3:::$cold/data/x"
			check "$backup" denied "$a" "arn:aws:s3:::$cold/config"
		done

		# Restore identity: lists, reads and thaws, nothing more.
		for b in "$hot" "$cold"; do
			check "$restore" allowed s3:ListBucket "arn:aws:s3:::$b"
			check "$restore" allowed s3:GetObject "arn:aws:s3:::$b/data/x"
			for a in s3:PutObject s3:DeleteObject s3:DeleteObjectVersion; do
				check "$restore" denied "$a" "arn:aws:s3:::$b/data/x"
			done
			check "$restore" denied s3:PutBucketPolicy "arn:aws:s3:::$b"
		done
		check "$restore" allowed s3:RestoreObject "arn:aws:s3:::$cold/data/x"
	done

	# The settings copy, alarms, metrics and alerts.
	check "$backup" allowed s3:ListBucket "arn:aws:s3:::$settings"
	check "$backup" allowed s3:GetLifecycleConfiguration "arn:aws:s3:::$settings"
	check "$backup" allowed s3:GetObject "arn:aws:s3:::$settings/settings"
	check "$backup" allowed s3:PutObject "arn:aws:s3:::$settings/settings"
	check_standard_only "arn:aws:s3:::$settings/settings"
	check "$backup" denied s3:DeleteObjectVersion "arn:aws:s3:::$settings/settings"
	for a in s3:PutBucketPolicy s3:PutBucketVersioning s3:PutLifecycleConfiguration; do
		check "$backup" denied "$a" "arn:aws:s3:::$settings"
	done
	for a in cloudwatch:DescribeAlarms cloudwatch:GetMetricData cloudwatch:GetMetricStatistics; do
		check "$backup" allowed "$a" "*"
	done
	check "$backup" denied cloudwatch:PutMetricAlarm "*"
	check "$backup" allowed sns:Publish "$topic"
	check "$backup" allowed sns:GetTopicAttributes "$topic"
	check "$backup" denied sns:Publish "arn:aws:sns:$region:$account:not-the-alert-topic"
	check "$backup" denied iam:CreateAccessKey "$backup"
	check "$restore" denied s3:GetObject "arn:aws:s3:::$settings/settings"
	check "$restore" denied iam:CreateAccessKey "$restore"

	if [ "$failures" -gt 0 ]; then
		echo "$failures checks failed" >&2
		exit 1
	fi
	echo "all checks passed"
}
