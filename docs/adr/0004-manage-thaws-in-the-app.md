---
status: accepted
---

# Manage thaws in the app

rustic's warm-up command handles packs in batches and waits for each command to exit. With a helper that blocks until its batch has thawed, batches run one after another. A large Deep Archive restore could take weeks, and early batches would expire before the download starts.

Rusticle instead asks rustic for the list of packs a restore needs, using a dry run with `--dry-run-warmup` and a helper command that records the list. It requests every thaw up front with the restore key, checks progress with the backup key by listing object restore status, and starts the rustic restore only when everything is readable. No rustic process runs during the wait, and the state survives a container restart.

## Considered Options

- **`warmup-s3-archives` with S3 Batch Operations and SQS.** Proven with rustic, but it needs a queue, a role and a work bucket for each repository, allows one restore at a time, and can be misled by stale queue messages.

## Consequences

The restore identity needs `s3:RestoreObject` on the cold bucket. Terraform no longer needs the queue, batch role or restore-work bucket. Plain rustic can't thaw archived data by itself, so the project also ships a standalone thaw script that works without Rusticle.
