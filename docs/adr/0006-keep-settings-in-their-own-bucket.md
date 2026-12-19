---
status: accepted
---

# Keep the settings copy in its own bucket

Losing the NAS must not mean recreating every plan by hand. Rusticle therefore saves an encrypted settings copy to a small S3 bucket of its own after each change. It is encrypted with a key derived from the repository password, so the recovery kit is enough to read it.

A normal backup can't do this job. In the archive classes, file contents go to cold storage, so reading the settings would first need a restore key and a thaw. The recovery kit can't either, because it is saved once and would go stale with every edit.

## Considered Options

- **Beside rustic's data in a hot bucket.** No new bucket, but an install has up to three hot buckets, and the file would have to stay clear of rustic's files and the missed-backup alarm.
- **In each snapshot's description.** Nothing extra to store, but it misses protection marks, edits since the last backup and plans that have never run.
- **A separate rustic repository.** Readable with plain rustic, but every small edit would start a process that uses 170 to 300 MB.

## Consequences

Terraform creates one more bucket, and the backup key can read and write the settings copy. Someone with only that key can replace or hide the copy, but can't read or forge it. Older versions stay recoverable for the recovery window. Plan settings can't be read without Rusticle, but backed-up files still can.
