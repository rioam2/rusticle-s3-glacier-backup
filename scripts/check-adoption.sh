#!/usr/bin/env bash
# Follows docs/guides/adopt-existing-setup.md on an invented existing setup,
# running the commands and files printed in the guide itself, and checks that no
# bucket, bucket setting or user is replaced or deleted. No AWS account: the
# setup in terraform/tests/existing-setup is applied to the S3 test server.
# Needs python3, terraform, the AWS CLI, curl, jq and network access to download
# moto and the AWS provider.
# Usage: check-adoption.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(cd "$(mktemp -d)" && pwd -P)
. "$here/s3-test-server.sh"
cleanup() {
	trap - EXIT
	[ -z "${server:-}" ] || kill "$server" 2>/dev/null || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

export AWS_DEFAULT_REGION=eu-north-1 AWS_CONFIG_FILE=/dev/null AWS_SHARED_CREDENTIALS_FILE=/dev/null AWS_PAGER=
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test TF_IN_AUTOMATION=1 TF_INPUT=0 TF_CLI_ARGS=-no-color

aws() { AWS_ENDPOINT_URL=$endpoint command aws "$@"; }
check() { # <what> <expected> <actual>
	if [ "$2" != "$3" ]; then
		printf 'FAIL  %s\nexpected:\n%s\ngot:\n%s\n' "$1" "$2" "$3" >&2
		exit 1
	fi
	echo "ok    $1"
}
quietly() { "$@" >"$work/log" 2>&1 || { cat "$work/log"; echo "failed: $*" >&2; exit 1; }; }
guide() { # <text>: the guide's code block that contains this text
	awk -v want="$1" '/^```/ { if (inside && index(text, want)) printf "%s", text; inside = !inside; text = ""; next }
		inside { text = text $0 "\n" }' "$here/../docs/guides/adopt-existing-setup.md" | grep . ||
		{ echo "no code block in the guide contains: $1" >&2; exit 1; }
}
follow() { # <text>: runs that block, stopping at the first failure
	guide "$1" >"$work/step.sh"
	bash -eu -o pipefail "$work/step.sh"
}
refused() { # <what> <resource> <plan arguments ...>: Terraform must refuse to replace the resource
	if terraform plan "${@:3}" >"$work/log" 2>&1; then
		echo "FAIL  $1: the plan succeeded" >&2; exit 1
	fi
	grep -q "Resource $2 has lifecycle.prevent_destroy" <(tr '\n' ' ' <"$work/log" | sed 's/│//g; s/  */ /g') ||
		{ cat "$work/log"; echo "FAIL  $1: not refused by prevent_destroy" >&2; exit 1; }
	echo "ok    $1"
}

start_test_server

### The existing setup, with a snapshot and a backup key in use

mkdir "$work/old-setup" "$work/rusticle"
cp "$here/../terraform/tests/existing-setup/main.tf" "$here/../terraform/.terraform.lock.hcl" "$work/old-setup"
use_test_server "$work/old-setup"
copy_terraform "$work/rusticle/terraform"
cd "$work/rusticle/terraform"
quietly terraform init
cd "$work/old-setup"
quietly terraform init -plugin-dir="$work/rusticle/terraform/.terraform/providers"
quietly terraform apply -auto-approve
unblocked() { # <command ...>: runs it without the cold bucket's HTTPS-only policy, because the test server uses plain HTTP
	aws s3api get-bucket-policy --bucket example-nas-cold --query Policy --output text >"$work/policy.json"
	aws s3api delete-bucket-policy --bucket example-nas-cold
	"$@"
	aws s3api put-bucket-policy --bucket example-nas-cold --policy "file://$work/policy.json"
}
echo snapshot >"$work/snapshot"
unblocked aws s3api put-object --bucket example-nas-cold --key snapshots/first --body "$work/snapshot" --storage-class DEEP_ARCHIVE --checksum-algorithm CRC32C >/dev/null
aws iam create-access-key --user-name example-nas-writer >/dev/null
kept() { # what must survive: the locked object, its version, and the backup key
	aws s3api list-object-versions --bucket example-nas-cold --query 'Versions[].[Key,VersionId,StorageClass]' --output text
	aws s3api head-object --bucket example-nas-cold --key snapshots/first --query ObjectLockRetainUntilDate --output text
	aws iam list-access-keys --user-name example-nas-writer --query 'AccessKeyMetadata[].AccessKeyId' --output text
}
before=$(unblocked kept)

### Follow the guide up to the plan

follow "terraform state pull"
cd "$work/rusticle/terraform"
guide "bucket_names" >terraform.tfvars
guide "moved {" >adopt.tf
follow "terraform state rm" >/dev/null
follow "terraform plan -out" >"$work/log" 2>&1 || { cat "$work/log"; exit 1; }
check "the guide's check passes" "OK: no bucket, bucket setting or user is replaced or deleted" "$(follow "terraform show -json")"

buckets() { terraform show -json adopt.tfplan | jq -r '.resource_changes[] | select(.type == "aws_s3_bucket") | "\(.change.actions | join(",")) \(.change.after.bucket) \(.previous_address // "-")"' | sort; }
check "the existing buckets move into Deep Archive, and the rest are created" "create rusticle-123456789012-glacier-cold -
create rusticle-123456789012-glacier-hot -
create rusticle-123456789012-glacier-ir-cold -
create rusticle-123456789012-glacier-ir-hot -
create rusticle-123456789012-settings -
update example-nas-cold aws_s3_bucket.cold
update example-nas-hot aws_s3_bucket.hot" "$(buckets)"
mv adopt.tfplan "$work/good.tfplan"

### Mistakes are caught before anything changes

refused "a bucket name left out is refused" 'module.repository\["DEEP_ARCHIVE"\].aws_s3_bucket.this\["\(hot\|cold\)"\]' -var 'bucket_names={}'
cp adopt.tf "$work/adopt.tf"
sed 's/DEEP_ARCHIVE/GLACIER/' "$work/adopt.tf" >adopt.tf
refused "the wrong storage class is refused" 'module.repository\["GLACIER"\].terraform_data.storage_class_guard' \
	-var 'bucket_names={"GLACIER"={hot="example-nas-hot",cold="example-nas-cold"}}'
rm adopt.tf
quietly terraform plan -out=adopt.tfplan
check "the guide's check names every resource whose moved block is missing" \
	"$(sed -n 's/^ *from *= *//p' "$work/adopt.tf" | sort)" \
	"$(follow "terraform show -json" | sed -n 's/^STOP: delete //p' | sort)"
cp "$work/adopt.tf" adopt.tf
mv "$work/good.tfplan" adopt.tfplan

### Apply, and check what the guide promises

follow "terraform apply adopt.tfplan" >"$work/log" 2>&1 || { cat "$work/log"; exit 1; }
check "the stored snapshot, its lock and the backup key are unchanged" "$before" "$(unblocked kept)"
check "the adopted cold bucket reports only to Rusticle's topics" \
	'["rusticle-delete-markers","rusticle-new-snapshots"] queues: 0' \
	"$(aws s3api get-bucket-notification-configuration --bucket example-nas-cold |
		jq -r '"\([.TopicConfigurations[].TopicArn | split(":")[-1]] | sort | tojson) queues: \(.QueueConfigurations // [] | length)"')"
check "the adopted cold bucket still locks for 180 days" "GOVERNANCE 180" \
	"$(aws s3api get-object-lock-configuration --bucket example-nas-cold --query 'ObjectLockConfiguration.Rule.DefaultRetention.[Mode,Days]' --output text | tr '\t' ' ')"
check "the users have no inline policies left" "" \
	"$(for u in writer reader; do aws iam list-user-policies --user-name "example-nas-$u" --query 'PolicyNames' --output text; done)"
check "the work bucket is left for its owner to delete" "example-nas-work" \
	"$(aws s3api list-buckets --query 'Buckets[].Name' --output text | tr '\t' '\n' | grep work)"
rm adopt.tf
quietly terraform plan -out=again.tfplan
# moto ignores the tags sent when a bucket is created, so the new buckets still need theirs.
check "with adopt.tf removed, a second plan changes nothing but the new buckets' tags" "" \
	"$(terraform show -json again.tfplan | jq -r '.resource_changes[] | select(.change.actions != ["no-op"])
		| select(.type != "aws_s3_bucket" or .change.actions != ["update"] or (.change.after.bucket | startswith("rusticle-") | not)
			or (.change | (.before | del(.tags, .tags_all)) != (.after | del(.tags, .tags_all))))
		| "\(.change.actions | join(",")) \(.address)"')"
