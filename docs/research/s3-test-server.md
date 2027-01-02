# The S3 test server

Checked on 2026-12-22 with **rustic 0.12.0** and **moto 5.2.7**, on macOS (arm64). CI runs it on Linux (amd64). Run every check again with:

```sh
scripts/check-s3.sh               # everything; CI splits the sections across four parallel jobs
scripts/check-s3.sh throttle      # one section
```

It starts moto on a local port, applies the real Terraform configuration to it (without lifecycle rules, unless `connection` or `remote_state` is among the sections), creates the backup and restore keys the way the Terraform output says, and then runs rustic with those keys. `scripts/check-adoption.sh` uses the same server to follow the [adoption guide](../guides/adopt-existing-setup.md), and `scripts/check-kit.sh` to follow a recovery kit, without Terraform or key policies. Section names appear in brackets. Each finding says whether it was **observed**, read in the **source**, taken from the **AWS documentation** or the **AWS API reference**, or **inferred**.

## Answers

| Question | Answer |
|---|---|
| Which test server? | moto, through [s3-test-server.py](../../scripts/s3-test-server.py), which changes seven things in it |
| Do backup, prune and check work while the backup key can't read cold objects? | Yes, in all three storage classes, with no refused request |
| Can the backup key create a repository? | Yes, in all three storage classes, at the top of a bucket. `config` is the one cold object the backup key may read, because `rustic init` checks for it with HeadObject |
| Is the dry run's pack list complete over S3 with only the backup key? | Yes, for a whole snapshot and for selected files |
| Do cold uploads carry a checksum and the right storage class? | Yes, every object, including objects under 128 KB. Without `checksum_algorithm`, rustic can't write to a cold bucket |
| Does rustic use multipart uploads? | No. A 68 MB pack was sent in one request |
| Does `throttle` limit upload speed? | Yes, to within 10%, but an object larger than its burst fails the backup, so packs need a size limit |
| Does an interrupted S3 upload resume after maintenance? | Yes. After two prunes with `--keep-pack 30d`, the next backup sent exactly what was not indexed |
| Does rustic read keys from `AWS_*` variables? | Yes. The profiles name no key |
| Does a conditional write protect the settings copy? | Yes. **Observed [plan]** with the backup key: `If-Match` with an older ETag and `If-None-Match: *` on an existing object get 412, `If-Match` on a deleted object gets 404, and `If-None-Match: *` works again behind a delete marker |

## Results that contradict the spec

Both are settled.

1. **The backup key couldn't create a repository. Settled in [#63](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/63).** The spec says a repository is created when a plan first uses its storage class, and the backup key is the only key Rusticle keeps. **Observed** in every class: `rustic init` sends HeadObject for `config` in the cold bucket and stops when it is refused. AWS counts HeadObject as `s3:GetObject`, which the backup policy denied on every cold object. The policy now allows it on `config` at the top of each cold bucket and still denies it on every other cold object. **Observed [classes]:** with that policy, `init` succeeds in every class with no refused request. **Not covered:** a repository in a folder of the bucket (`root` other than `/`) has its `config` elsewhere, so the backup key can't create one. Real AWS hasn't been tried.
2. **An upload limit lets one burst through at full speed. Settled in [#64](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/64).** The spec wants one upload speed limit for the install. **Observed [throttle]:** a backup fails at once with "burst size is smaller than the request size" when a pack is larger than the burst. **Source (OpenDAL 0.59.5, `ThrottleLayer`):** the burst is the most that can pass at once, so it must be at least the largest object. By default packs grow with the repository, so no fixed burst is safe. Repositories are therefore created with a 32 MiB pack size limit, which lets the burst stay at 64 MiB. See [Pack sizes](#pack-sizes-throttle). An earlier version of this page said that packs reach about 1 GiB in a 1 TiB repository. That was wrong by a factor of 16: it is 64 MiB.

## Choosing a server

Only moto was run here. The others are rated from their own documentation, so treat those cells as unverified.

| | Object Lock | Versioning | Archive storage classes | Key policies | Upload checksums | Also stands in for IAM, SNS, CloudWatch | Runs in CI |
|---|---|---|---|---|---|---|---|
| **moto** (observed) | Yes: default retention, locked versions can't be deleted, uploads without a checksum refused | Yes | Yes: `GLACIER` and `DEEP_ARCHIVE` refuse reads with `InvalidObjectState` until thawed | IAM users and policies; S3 only, with gaps below | Stored, not verified | Yes | `pip install`, about 20 s |
| MinIO | Yes | Yes | No: accepts `STANDARD` and `REDUCED_REDUNDANCY` only | Its own IAM, not AWS's API | Yes | No | No published binaries or images for the free edition since 2025 |
| Ceph RADOS Gateway | Yes | Yes | Class names can be configured, but objects stay readable | Subset of IAM | Yes | No | Needs a Ceph cluster |
| LocalStack | Through moto | Through moto | Through moto | Enforced only in the paid edition | Through moto | Yes | Needs an account |
| Garage, SeaweedFS, Versity Gateway | Varies, none in Garage | Varies, none in Garage | No | No AWS-style identity policies | Varies | No | Yes |

**Chosen: moto.** It is the only one that refuses reads from archived data until a thaw, which most of the security design depends on. It also stands in for IAM, STS, SNS and CloudWatch, so one server covers backups, restores and alerts. Its gaps are listed below, and each is covered elsewhere.

## Changes to moto

[s3-test-server.py](../../scripts/s3-test-server.py) runs moto with six changes. Each makes it closer to AWS, skips a check it gets wrong or, for the last, saves memory:

- **Checksums with Object Lock.** moto requires `Content-MD5` or `x-amz-sdk-checksum-algorithm` on uploads that Object Lock retains. AWS also accepts an `x-amz-checksum-crc32c` header alone, which is all rustic sends. **Observed:** without the change, `rustic init` fails on the first cold upload. Uploads with no checksum at all are still refused.
- **Signatures aren't checked.** **Observed:** moto rejects rustic's listings with `SignatureDoesNotMatch`, although the AWS CLI's listings with the same key pass. The key still decides whose policies apply.
- **`NotResource` works.** The backup policy denies reads of everything except the objects it names, with `NotResource`. **Source:** moto ignores that element and lets the statement permit every request, so without the change the backup key could read every cold object.
- **Only S3 requests are checked against policies.** **Observed:** the backup key was refused CloudWatch reads and publishing to the alert topic, which its policy allows. **Source:** moto takes the action name from the request's signing scope, so CloudWatch requests become `monitoring:*`, and checks other services' requests against the resource `*` by default, which a policy naming the alert topic doesn't match.
- **Thaw status in listings.** moto ignores a listing's request for `RestoreStatus`. The change adds it in the form the AWS API reference describes. It only stands in for AWS: whether real listings behave this way is still to be checked ([#9](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/9)).
- **Listing versions without copying contents.** **Source:** for each page of a version listing, moto copies every version in the bucket with its contents, and never frees the copies. **Observed:** the attack drill used up 7 GB and the server was killed. The change leaves the contents out of the copies.

`check-s3.sh` also removes, before the run, every policy statement that has a condition, and prints them. **Source:** moto evaluates only `StringEquals`, and treats a statement whose condition it can't evaluate as if it always applied. The storage class statements would refuse every upload, and the HTTPS-only bucket policies would refuse everything.

## What the test server can't prove

| Gap | Covered by |
|---|---|
| The storage class statements in the backup policy (removed) | Policy simulation: [simulate-policies.sh](../../scripts/simulate-policies.sh) checks the right class and wrong ones in the cold, hot and settings buckets. That an upload in parts still works: real AWS run |
| HTTPS-only bucket policies (removed); the test server uses plain HTTP | Real AWS run before each release |
| SNS and CloudWatch permissions of each key (not checked) | Policy simulation |
| Request signatures (not checked) | Real AWS run |
| AWS's answers to the key check's requests for objects that don't exist: 403 if the key may not, otherwise 404, or 204 for deleting a version | Real AWS run. A different answer makes the check fail, so it never accepts a key by mistake |
| Permission to read a cold object. **Observed** on real AWS on 2026-12-28: `GetObject` for a missing object answers `NoSuchKey` even to the backup key, which its policy denies, so the key check only tries objects that exist. moto answers `AccessDenied` instead. Expected but not yet observed: `AccessDenied` for an archived object that exists, or `InvalidObjectState` if the key may read it | Policy simulation, and a real AWS run |
| Permission to change an object's lock (`s3:PutObjectRetention`), which the key check doesn't try. **Observed** on real AWS on 2026-12-28: `PutObjectRetention` for a missing object answers `NoSuchKey` even to the backup key, which its policy denies, so the answer says nothing about the key | Policy simulation |
| Checksum values: moto stores them without checking | Real AWS run |
| The 409 that AWS can send for conditional writes at the same moment | Stand-in: `TestTheCopyOnAWSIsNeverOverwrittenBlindly` |
| Thaw status in object listings: added by `s3-test-server.py`, because moto doesn't return `RestoreStatus` | Real AWS ([#9](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/9)) |
| Thaw timing, expiry and retrieval tiers. A pack being thawed is already readable | Stand-in, partly: tests set how many status reads a thaw takes. Real AWS acceptance for the rest |
| Lifecycle rules: storage class fallback, expiry of old versions and delete markers | Real AWS run. Every upload names its class, so the fallback is never needed |
| Storage metrics: AWS publishes them daily, moto never does | Stand-in: tests put the metric, and the backup key reads it [stand_in] |
| Alarm evaluation: moto never changes an alarm's state by itself, and publishes no SNS metrics for the alarms to count | Stand-in: tests set the state, and the backup key reads it [stand_in]. Real AWS acceptance for the alarms themselves |
| Delete marker events: moto announces a deletion as `ObjectRemoved:Delete`, which the mass-deletion topic doesn't subscribe to [stand_in] | Real AWS acceptance. New snapshots are announced as on AWS |
| SNS topic policies that let S3 publish: not evaluated | Real AWS acceptance |
| Tags on new buckets: moto ignores tags sent when a bucket is created, so a second Terraform plan adds them | Real AWS run |
| The budget: moto can't read a budget's subscribers back, so neither check creates it | Terraform tests (`scripts/test-terraform.sh`) and real AWS |
| Alert email: nothing is sent, and email subscriptions count as neither confirmed nor pending | Stand-in: a queue on the same topic receives each alert [stand_in]. Real AWS acceptance for the email and its confirmation |
| Permission to bypass Object Lock (`s3:BypassGovernanceRetention`): moto needs the bypass header to delete a locked version, but doesn't check that the key may send it [drill] | Real AWS run of the attack drill before 1.0. That the backup key is refused it: policy simulation |
| Storage class in a list of versions, which `rollback.sh` uses to notice a hot or settings file that was uploaded again as archived. moto returns the class; the AWS API reference names only `STANDARD` as a value there | Real AWS run of the attack drill. If AWS doesn't return it, `rustic check` at the end of the guide has to find such hot files |
| Minimum storage duration charges | Real AWS run |
| Deactivated access keys: moto still accepts them. The drill's refusal comes from the policy that blocks the user | Real AWS run |

The check named "email subscriptions the test server counts as confirmed and pending: 0 0" pins that gap, so a moto upgrade that closes it fails the run until this page is updated.

## Backup, maintenance and restore [classes]

For each storage class: `init`, two backups, `forget --keep-last 1`, two prunes and `check`, all with the backup key. Then pack lists with the backup key, and restores with the restore key.

- **Observed:** init, backup, forget, prune and check exited with 0, and the test server refused no request during them or during the dry runs.
- **Observed:** every object in each cold bucket, 265 of them under 128 KB, had the plan's storage class and a crc32c checksum, including the empty folder markers rustic writes and the snapshot, index and key files. Hot objects were all `STANDARD`.
- **Observed** in the request headers on 2027-01-01, also for Rusticle's own backups in [plan]: rustic 0.12.0 named no storage class on any of its 1,081 uploads to the hot buckets, and the repository's class on every cold one. None was a multipart upload. The policy's rule for hot uploads therefore refuses none of them.
- **Observed:** each bucket held one object under `snapshots/` after `forget --keep-last 1`, with `root = "/"`.
- **Observed:** for the whole snapshot, the dry run with the backup key listed exactly the data packs in the cold bucket. For two selected files it listed 2 or 3 packs of 9 or 10.
- **Observed:** reading a cold pack with the backup key gave `AccessDenied`, and so did one object of every other kind and the names `data/config`, `config/x` and `configx`. Reading `config` itself worked in Instant Retrieval and gave `InvalidObjectState` in the other two classes, where HeadObject still works. With the restore key, Flexible Retrieval and Deep Archive gave `InvalidObjectState` until thawed, and Instant Retrieval was readable. A restore before the thaw failed (exit code 134).
- **Observed:** with only the selected files' packs thawed, their restore exited with 0, printed `restore done` and matched the source. After thawing the rest, the whole snapshot did too.

This settles "To verify early" item 1 on S3, apart from thaw status in real listings.

## Rusticle's connection test [connection]

The real service tests each key against empty buckets.

- **Observed:** it accepts the backup key, although that key may read `config` in the cold buckets.
- **Observed:** it refuses the admin and restore keys, and keys that differ from the backup key in one permission: deleting versions or thawing.
- **Observed:** no bucket held an object, version or delete marker afterwards.

The `plan` section tests the backup key again once a bucket holds archived data, which it must not be able to read.

## Checksums and pack sizes [checksums]

- **Observed:** a cold upload without a checksum was refused (with `AWS_REQUEST_CHECKSUM_CALCULATION=when_required`, because the AWS CLI otherwise adds one). The same upload to a hot bucket was accepted.
- **Observed:** without `checksum_algorithm = "crc32c"`, `rustic init` failed on its first cold upload.
- **Observed:** with `--set-datapack-size 64MiB`, a 68 MB pack was sent in one PUT. No multipart upload was started in the whole run. **Inferred:** the backup policy's note about multipart uploads, which send no storage class, doesn't apply to rustic.

## Upload speed limit [throttle]

```toml
[repository.options-cold]
throttle = "4MiB,16MiB"   # rate per second, burst
```

| Run | Sent to the cold bucket | Took | At the set rate |
|---|---|---|---|
| 1 | 50.3 MB | 8.6 s | 8.0 s |
| 2 | 50.3 MB | 8.7 s | 8.0 s |
| 3 | 50.3 MB | 8.7 s | 8.0 s |

- **Observed:** each run took 7 to 9% longer than the rate allows after the first burst, which includes rustic starting and reading the source. The check accepts 0.95 to 1.25 times.
- **Observed:** with a 1 MiB burst and 4 MiB packs, the backup failed within a second with exit code 1, and the error names the burst.
- **Source (OpenDAL 0.59.5, which rustic 0.12.0 uses):** the limit applies to writes only, so it doesn't slow restores. **Source (rustic_backend 0.8.0):** `options-cold` applies to the cold bucket only, so uploads to the hot bucket, which are metadata, aren't limited.

This settles "To verify early" item 6, with the pack size limit below.

### Pack sizes [throttle]

Added on 2026-12-26, on Linux (arm64). **Source** here means rustic_core 0.14.0, which rustic 0.12.0 uses. 0.13.0 sizes packs the same way.

Of the results below, `check-s3.sh throttle` repeats only the timed backup of a grown repository and its failure without the limit. The pack sizes on local folders, `prune`, `rustic config`, the listing sizes, the failure on a large tree pack and the memory figures were measured once by hand.

| `init` or `config` option | Data packs | Tree packs | Default |
|---|---|---|---|
| Starting size | `--set-datapack-size` | `--set-treepack-size` | 32 MiB, 4 MiB |
| Growth factor | `--set-datapack-growfactor` | `--set-treepack-growfactor` | 32 |
| Size limit | `--set-datapack-size-limit` | `--set-treepack-size-limit` | None, so 4,076 MiB |

- **Source:** the target size is the starting size plus the growth factor times the square root of the bytes stored in packs of that kind, up to the size limit. With the default factor that adds 1 MiB for each square root of the size in GiB. So data packs reach 64 MiB at 1 TiB and 133 MiB at 10 TiB. A limit below the starting size also wins.
- **Observed** on local folders, with a growth factor of 8192: packs of 112.0 and 148.9 MiB where the formula gives targets of 110.1 and 147.1 MiB. With a 32 MiB limit, the same data gave packs of up to 34.5 MiB. The default factor wasn't observed at a large size.
- **Source:** the limit is a target, not a maximum. rustic closes a pack once it has reached the target, so a pack can pass it by one chunk (8 MiB at most by default) and the pack's header (about 0.4 MiB at most, for 10,000 chunks). **Inferred:** a data pack with a 32 MiB limit is never larger than about 40.5 MiB. A pack is also closed after 10,000 chunks or 5 minutes.
- **Source:** prune uses the same limit for the packs it writes. **Observed:** `prune --repack-all` rewrote packs of up to 148.9 MiB as packs of up to 34.3 MiB.
- **Observed** on a local folder: `rustic config --set-datapack-size-limit` sets the limit on an existing repository, and new packs obey it. Existing packs stay as they are. Not tried with the backup key.
- **Tree packs are not bounded.** **Source:** rustic stores each folder's listing as one piece, however large. **Observed:** a listing took 35 bytes for each chunk of a large file and 56 bytes for each small file with a short name, and a backup failed when its 3.5 MB tree pack was larger than the burst. **Inferred:** a 64 MiB burst has room for a single file of about 1.6 TiB (at 1 MiB chunks) or about a million files directly in one folder. Beyond that, a backup with an upload limit fails with the burst error. **Inferred** from the formula: tree packs need no limit of their own, because their target grows slowly, to 8 MiB at 16 GiB of listings.
- **Observed:** with a 32 MiB limit, 256 times the default growth factor and a 64 MiB burst, 201 MB sent to a repository of 100 MB took 16.6 s, against 16.0 s at the set rate of 8 MiB/s. The largest object was 35.4 MB, and 40.1 MB (38.3 MiB) in another run. Without the limit the same backup failed on the burst. This ran the section's own code, but with buckets made by the AWS CLI and no key policies.

**Why 32 MiB and 64 MiB:**

- **Burst:** 64 MiB covers the largest data pack and leaves room for large folder listings. At 20 Mbit/s it is 27 seconds of upload (calculated). A 128 MiB burst would double both that and the largest single file.
- **Object count and requests (estimates):** 10 TiB makes about 330,000 packs, against 170,000 with a 64 MiB limit and 110,000 with none. At no more than $0.05 per 1,000 uploads (N. Virginia, from the AWS price lists for [S3](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonS3/current/us-east-1/index.json) and [Deep Archive](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonS3GlacierDeepArchive/current/us-east-1/index.json)), that is about $16, $8 and $6, paid once.
- **Partial restores and pruning (inferred):** AWS thaws whole packs, and partly used cold packs are never repacked, so smaller packs waste less of both.
- **Memory (observed, one run each):** a 600 MB backup at a limited speed peaked at 272 MB with 32 MiB packs and 368 MB with 128 MiB packs. A 32 MiB limit also keeps packs at the size used in [the memory measurements](rustic-memory.md).

## Interrupted upload [interrupted_upload]

A 300 MB file with chunks of about 2 KiB, so that rustic saves an index after 50,000 chunks. The backup was slowed to 20 MiB/s and killed with SIGKILL once an index appeared.

- **Observed:** no snapshot was written. 154 MB of 300 MB were in the saved index.
- **Observed:** two prunes with `--keep-pack 30d --keep-marked 0s` exited with 0, and the next backup sent 146 MB, exactly what was not indexed.

This confirms "To verify early" item 7 on S3, including after maintenance, as [rustic's behavior](rustic-behavior.md#interrupted-uploads-and-pruning-interrupted_upload) found locally.

## The stand-in AWS endpoint [stand_in]

The same server stands in for the AWS calls Rusticle makes besides rustic's:

- **Thaw requests and status:** the restore key requests a thaw, and HeadObject reports `ongoing-request="true"`, then `"false"`. The state manager in moto's `/moto-api/state-manager/set-transition` sets how many reads a thaw takes. The backup key's HeadObject is refused. Listings report the same status.
- **Storage metrics:** a test puts `BucketSizeBytes` in the `AWS/S3` namespace, and the backup key reads it with GetMetricStatistics.
- **Alarm state:** a test sets the state of the missed-backup alarm that Terraform created, and the backup key reads it with DescribeAlarms. Its email starts off, as the spec requires.
- **Bucket events:** a new object under `snapshots/` in a cold bucket is announced on the topic the missed-backup alarm counts.
- **Alert email:** the backup key publishes to the alert topic, and a queue subscribed to the same topic receives the message.
- **Refused reads:** as in [classes], `AccessDenied` for the backup key and `InvalidObjectState` before a thaw.

## Restoring without Rusticle [guide]

For each storage class, the check runs the commands in [the restore guide](../restore-without-rusticle.md) as written, with its placeholders filled in and a restore key made by its first command. Thaws take two status reads.

- **Observed:** each restore exited with 0, printed `restore done` and matched the source.
- **Observed:** the paths that rustic passes through `%paths` are the S3 keys of the packs in the cold bucket.
- **Observed:** [thaw.sh](../../scripts/thaw.sh) requested one thaw for each listed pack, and none when run again. Instant Retrieval needed none.
- Throttling, refused choices and AWS errors are tested with a stand-in for the AWS CLI (`scripts/thaw_test.go`), because moto never throttles.

## Rolling back [drill]

The attack drill deletes everything in Instant Retrieval, overwrites everything in Deep Archive, and does both in Flexible Retrieval, all with the backup key. It also adds false snapshots and overwrites the settings copy 1,100 times. One file in the settings bucket is uploaded again as `DEEP_ARCHIVE` with the admin key, because on AWS the policy refuses the backup key that. Then it runs the commands in [the rollback guide](../guides/roll-back-tampered-storage.md) as written, with [rollback.sh](../../scripts/rollback.sh).

- **Observed:** the versions that were permanently deleted are exactly those the preview lists as `DELETE FOREVER`, all in cold buckets. The preview itself changed nothing.
- **Observed:** afterwards every bucket had the same files as before the attack, `rustic check` passed, and each storage class restored to files that match the source.
- **Observed:** the admin key could delete a locked version with `BypassGovernanceRetention`, and was refused without it. **AWS API reference:** the header needs the `s3:BypassGovernanceRetention` permission.
- **Observed:** a delete marker in a cold bucket was removed by its version ID without a bypass.
- **Observed:** `aws s3api list-object-versions` read all 1,100 versions of one file and the file after it. The server returns 1,000 at a time.
- **Observed:** the AWS CLI lists versions and delete markers apart and to the second, so it doesn't show which came last within one. A listing that starts at the marker does, because it returns only what is older. **AWS documentation:** S3 lists the versions of a file newest first, and starts right after the version named by both markers.
- **Observed:** a copied-back file has the ETag of its source, which is how a second run knows it is done. **AWS API reference:** with SSE-S3, the ETag of an object stored by PUT or copy is the MD5 of its contents. This doesn't hold for uploads in parts, which rustic never makes.
- **Observed:** the AWS CLI ends a copy source at the first `?versionId=`, so `rollback.sh` names a file that contains this text in another form.
- **AWS documentation** (not reproduced here): the date of a file uploaded in parts is when its upload started, so a thief can backdate a version by up to a day, after which the lifecycle rule ends unfinished uploads. The guide says to choose a time before the theft.
- **Not covered:** names with a line break, which moto can't store. `scripts/rollback_test.go` tests them with a stand-in for the AWS CLI, along with failures partway and storage that changes after the preview.

## Remote state and the pipeline's roles [remote_state]

This follows the [remote state and pipeline guide](../guides/remote-state-and-pipeline.md) with its example files:

- **Observed:** after moving the state to S3, a plan had nothing to change, the list of resources was the same and the local state file held none. Moving it back also left nothing to change.
- **Observed:** with the plan role, a plan was made and no request was refused. With the apply role, that saved plan was applied, and no request was refused.
- **Observed:** a second apply of the same plan was refused as stale, and a plan was refused while someone else held the lock.
- **Observed:** neither role could read objects in the hot or settings bucket or delete one from the hot bucket, and the plan role couldn't write the state.

**Not proved here:** who may use the roles, because moto checks neither GitHub's token nor the trust policy. moto also names some S3 permissions differently from AWS and doesn't check other services, so a missing permission would show only on real AWS. The apply role's rule against attaching unrelated policies is removed because it has a condition; `scripts/test-terraform.sh` checks how it is written.
