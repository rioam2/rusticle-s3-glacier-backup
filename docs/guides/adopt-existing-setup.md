# Adopt an existing setup

If you already back up with rustic to a hot and a cold bucket that Terraform created, you can bring them under Rusticle's Terraform and keep the data where it is. Your repository takes the place of its storage class. The buckets for the other two classes and the settings bucket are created new.

**Never apply a plan that replaces or deletes a bucket.** [Step 5](#5-make-a-plan-and-check-it) has the check. Nothing on AWS changes before step 6.

Every bucket, user and resource name below is an example; use your own. `scripts/check-adoption.sh` runs this guide's Terraform commands and files on an invented setup, against a local test server. They haven't been run against real AWS.

## What you need

- The state of your old setup, and AWS admin credentials.
- Terraform 1.7 or later and [jq](https://jqlang.org).
- Version 6 of the `hashicorp/aws` provider in the old setup. If it uses an older one, upgrade and apply it there first.
- One hot and one cold bucket in the same account and region, both versioned.
- Another way to restore. Rusticle can't use the storage yet, and old restore scripts that use S3 Batch Operations stop working after step 6.

Check these too:

1. **The old setup has nothing left to apply.** `terraform plan` in its folder says `No changes`.
2. **The cold bucket's storage class.** It must be `GLACIER_IR`, `GLACIER` or `DEEP_ARCHIVE`. Ask the data itself:

   ```sh
   aws s3api list-objects-v2 --bucket example-nas-cold --prefix data/ --max-items 1 --query 'Contents[0].StorageClass'
   ```

3. **Object Lock on the cold bucket.** It can't be turned off, and Rusticle expects it on. The default retention should be `GOVERNANCE` for 90 days, or 180 for `DEEP_ARCHIVE`:

   ```sh
   aws s3api get-object-lock-configuration --bucket example-nas-cold
   ```

   Rusticle's Terraform sets other values to these. That affects only new uploads; stored data keeps its lock. If the command finds no configuration, turn Object Lock on first with `aws s3api put-object-lock-configuration`. Data stored before that has no lock.
4. **No Object Lock on the hot bucket.** The same command must fail for it. Rusticle's hot buckets have no lock, so Terraform would have to replace a locked one, and refuses.

## 1. Copy the state

Clone Rusticle next to your old Terraform folder. Its `terraform/` folder must never have been applied: this step would overwrite its state. From your old folder, run:

```sh
test ! -e ../rusticle/terraform/terraform.tfstate &&
  (umask 077 && terraform state pull > ../rusticle/terraform/terraform.tfstate)
```

This also works if the old state is remote. The old state stays as it was, so you can delete the copy and start over at any time before step 6.

## 2. Keep the names

In Rusticle's `terraform/` folder, create `terraform.tfvars`:

```hcl
region               = "eu-north-1"
alert_email          = "you@example.com"
recovery_window_days = 120

bucket_names = {
  DEEP_ARCHIVE = { hot = "example-nas-hot", cold = "example-nas-cold" }
}
user_names = {
  backup  = "example-nas-writer"
  restore = "example-nas-reader"
}
```

- `bucket_names`: your buckets, under the storage class you found above.
- `user_names`: your IAM users. Keeping a user keeps its access keys working.
- `recovery_window_days`: at least as long as your buckets keep old versions now. A shorter window makes AWS permanently delete older versions soon after the apply.

SNS topics, alarms and the budget can't keep their names. Terraform creates Rusticle's own and deletes the old ones.

## 3. Say where each resource moves

List what the old setup manages:

```sh
terraform state list
```

Run it in the old folder. Then create `adopt.tf` in Rusticle's `terraform/` folder, with one `moved` block for each resource that belongs to the two buckets or the two users, and one for the guard against changing the storage class if you have one. Each `from` is an address from your list. Each `to` stays as below, except that `DEEP_ARCHIVE` becomes your class.

```hcl
# Buckets
moved {
  from = aws_s3_bucket.hot
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket.this["hot"]
}
moved {
  from = aws_s3_bucket.cold
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket.this["cold"]
}

# The guard against changing the storage class
moved {
  from = terraform_data.class_guard
  to   = module.repository["DEEP_ARCHIVE"].terraform_data.storage_class_guard
}

# Bucket settings
moved {
  from = aws_s3_bucket_versioning.hot
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_versioning.this["hot"]
}
moved {
  from = aws_s3_bucket_versioning.cold
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_versioning.this["cold"]
}
moved {
  from = aws_s3_bucket_object_lock_configuration.cold
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_object_lock_configuration.cold
}
moved {
  from = aws_s3_bucket_lifecycle_configuration.hot
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_lifecycle_configuration.this["hot"]
}
moved {
  from = aws_s3_bucket_lifecycle_configuration.cold
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_lifecycle_configuration.this["cold"]
}
moved {
  from = aws_s3_bucket_public_access_block.all["hot"]
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_public_access_block.this["hot"]
}
moved {
  from = aws_s3_bucket_public_access_block.all["cold"]
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_public_access_block.this["cold"]
}
moved {
  from = aws_s3_bucket_server_side_encryption_configuration.all["hot"]
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_server_side_encryption_configuration.this["hot"]
}
moved {
  from = aws_s3_bucket_server_side_encryption_configuration.all["cold"]
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_server_side_encryption_configuration.this["cold"]
}
moved {
  from = aws_s3_bucket_policy.all["hot"]
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_policy.this["hot"]
}
moved {
  from = aws_s3_bucket_policy.all["cold"]
  to   = module.repository["DEEP_ARCHIVE"].aws_s3_bucket_policy.this["cold"]
}
moved {
  from = aws_s3_bucket_notification.cold
  to   = aws_s3_bucket_notification.cold["DEEP_ARCHIVE"]
}

# Users
moved {
  from = aws_iam_user.writer
  to   = aws_iam_user.backup
}
moved {
  from = aws_iam_user.reader
  to   = aws_iam_user.restore
}
```

- **Leave out a block if you have no such resource**, or if its address is already the same on both sides.
- **Move every bucket setting, not only the buckets.** A bucket has one versioning, policy and notification configuration. If you don't move one, Terraform creates the new and deletes the old in any order, and the deletion can win. A lost notification silences the missed-backup alarm.
- **Leave out inline user policies.** Terraform deletes them and attaches Rusticle's managed policies in the same apply.
- **If Terraform doesn't manage your users,** leave out their blocks and `user_names`. Rusticle creates new users. After step 6, make a new backup key with the command in the `key_commands` output, switch your backups to it, and delete the old users.

## 4. Set the Batch Operations parts aside

Rusticle requests each thaw directly, so a setup built on S3 Batch Operations has parts that are no longer needed:

| No longer needed | What happens to it |
|---|---|
| Queue for thaw events, and its policy | Deleted in step 6 |
| Role for the batch jobs, and its policy | Deleted in step 6 |
| Notification when an object is thawed | Removed in step 6, when Rusticle's notifications replace the bucket's whole configuration |
| The restore user's permissions to create jobs, pass the role, read the queue and use the work bucket | Deleted in step 6, with its inline policy |
| Work bucket for manifests and reports | You delete it in step 7 |

Take the work bucket and its settings out of the copied state, so that a correct plan deletes no bucket at all. In Rusticle's `terraform/` folder:

```sh
terraform init
terraform state rm \
  'aws_s3_bucket.work' \
  'aws_s3_bucket_public_access_block.all["work"]' \
  'aws_s3_bucket_server_side_encryption_configuration.all["work"]' \
  'aws_s3_bucket_policy.all["work"]'
```

This changes only the state; the bucket stays on AWS. Do the same with any `aws_iam_access_key`: otherwise Terraform deletes the key.

## 5. Make a plan and check it

```sh
terraform plan -out=adopt.tfplan
```

Then run this check:

```sh
terraform show -json adopt.tfplan | jq -r '
  [.resource_changes[]
    | select(.type | test("^(aws_s3_.*|aws_iam_user|aws_iam_access_key|terraform_data)$"))
    | select(.change.actions | index("delete"))
    | "STOP: \(.change.actions | join(" and ")) \(.address)"]
  | if length == 0 then "OK: no bucket, bucket setting or user is replaced or deleted" else .[] end'
```

**Go on only if it prints `OK`.** Each `STOP` line is a resource without a correct `moved` block. Fix `adopt.tf` and make a new plan.

Also read the plan with `terraform show adopt.tfplan`:

- Your two buckets say `has moved to` and change only their tags. The buckets of the other two classes and the settings bucket are created.
- Your bucket policies, lifecycle rules and notification are updated in place.
- What is deleted: the queue, the batch role, inline user policies, and the old topics, alarms and budget. If anything else is, find out why first.

**If the plan fails with `Instance cannot be destroyed`,** Terraform refused to replace a bucket or the guard. A name in `bucket_names`, the storage class, or the hot bucket's Object Lock doesn't match. Correct that. Never remove `prevent_destroy` to get past it.

`prevent_destroy` alone doesn't protect you. It covers only resources that are in the configuration, so an old bucket without a `moved` block is planned for deletion without an error. Only the check finds that.

## 6. Apply that plan

First wait until no backup, thaw, restore or batch job is running, and turn off scheduled backups and any pipeline that applies the old setup. Then apply the plan you checked:

```sh
terraform apply adopt.tfplan
```

`terraform plan` now says `No changes`. Delete `adopt.tf` and `adopt.tfplan`; the plan file holds a copy of your state.

**Never apply the old setup again.** Its state still lists your buckets. Keep it only until step 7 is done.

## 7. Finish

1. **Confirm the alert email** and activate the cost tag, as in [Alerts from AWS](../../README.md#alerts-from-aws). The tag changed to `Project = rusticle`.
2. **Check the keys' limits** with `scripts/simulate-policies.sh`. If it reports that a key can do too much, look for policies or groups added to the user outside Terraform.
3. **Turn backups on again and run one.** Then check that its snapshot reached the missed-backup alarm:

   ```sh
   aws cloudwatch describe-alarms --alarm-names rusticle-missed-backup --query 'MetricAlarms[0].StateValue'
   ```

   It should turn `OK` soon after the backup. If it stays at `ALARM`, no snapshot was counted: check that `aws s3api get-bucket-notification-configuration --bucket example-nas-cold` names the `rusticle-new-snapshots` topic.
4. **Turn the missed-backup alarm on**, because it starts off: set `missed_backup_alarm_enabled = true` in `terraform.tfvars` and run `terraform apply`. Until then, nothing tells you that backups stopped.
5. **Delete the work bucket**, once you no longer need its manifests and reports. This deletes everything in it:

   ```sh
   aws s3 rb --force s3://example-nas-work
   ```

6. **Point your old scripts at Rusticle's alert topic**, `rusticle-alerts`, if they publish failures. The backup key may no longer publish to another one.
