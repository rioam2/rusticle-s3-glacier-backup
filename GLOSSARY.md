# Rusticle

Rusticle backs up a NAS to AWS Glacier storage classes and restores from them. These are the words the UI, code and docs use.

## Language

### Backing up

**Repository**:
One encrypted store of backed-up data on AWS, with exactly one storage class. An install has at most one repository per storage class. Data is deduplicated within a repository, never across repositories.
_Avoid_: Vault, bucket, target

**Storage class**:
The AWS Glacier price and speed level where a plan's data is kept: Instant Retrieval, Flexible Retrieval or Deep Archive. This is the word the UI uses; repositories stay in the background.
_Avoid_: Tier, storage tier

**Source**:
A folder on the NAS that has been made available to Rusticle, read-only.
_Avoid_: Volume, share, input

**Plan**:
A named set of folders within the sources, with its exclusions, schedule, retention and one storage class.
_Avoid_: Job, profile, backup set

**Disabled plan**:
A plan the user has turned off. It runs no scheduled backups and no retention until the user enables it again.
_Avoid_: Paused plan

**Paused plan**:
A plan brought back by recovery that the user has not resumed yet. It runs no backups and no retention.
_Avoid_: Disabled plan

**Run**:
One execution of any operation: a backup, restore, maintenance, or snapshot deletion. It has a start, a result and a log.
_Avoid_: Job, task, operation

**Snapshot**:
The state of a plan's folders at one moment, as recorded in a repository by a backup run.
_Avoid_: Backup (as a noun for the result), version, archive

**Unassigned snapshot**:
A snapshot in the repository that belongs to no current plan, for example one made before Rusticle was connected.
_Avoid_: Orphan, legacy snapshot

**Protected snapshot**:
A snapshot that retention never removes and that cannot be deleted until its protection is lifted.
_Avoid_: Pinned, locked (locked means retained by AWS)

### Keeping and removing

**Retention**:
A plan's rule for which of its snapshots to keep. It covers only snapshots in the plan's current storage class.
_Avoid_: Forget policy, pruning policy

**Maintenance**:
The recurring run on a repository that applies retention, removes unused data and checks integrity.
_Avoid_: Cleanup, prune

**Locked data**:
Stored data that AWS will not permanently remove before a fixed date, even after Rusticle deletes it.
_Avoid_: Protected data

**Recovery window**:
The number of days AWS keeps deleted or replaced data so that an admin can bring it back.
_Avoid_: Grace period, noncurrent retention

**Rollback**:
Returning the stored data on AWS to how it was at a chosen time, to undo tampering. An AWS admin does this outside Rusticle.
_Avoid_: Restore, undelete

**Repository size**:
The size of the data the repository currently uses.

**Billed size**:
The size AWS charges for. It includes deleted data that is still locked or awaiting expiry, and unused data in partly used packs, so it is usually larger than the repository size.

### Restoring

**Restore**:
A run that copies files from a snapshot into the restore folder.
_Avoid_: Recovery, download

**Restore folder**:
The one folder on the NAS that restores may write to.

**Thaw**:
The waiting phase of a restore in which AWS makes archived data temporarily readable.
_Avoid_: Warm-up, rehydrate, retrieval

**Thaw window**:
The number of days thawed data stays readable.

### Access

**Backup key**:
The one AWS key Rusticle stores, used for every storage class. It can add and hide data but cannot read archived data or permanently delete anything.

**Restore key**:
The AWS key a person supplies for one restore. It can read archived data and is never stored.

**Repository password**:
The password that encrypts the repositories. All repositories share it, except a connected existing one, which keeps its own. Without it the data cannot be recovered by anyone.

**Admin password**:
The password for signing in to the web UI. It is unrelated to the repository password.

**One-time code**:
The code in the container log that proves the person doing setup controls the container. It changes with each start and stops working once setup is finished.
_Avoid_: Setup token, PIN

**Encryption key**:
The key that encrypts the secrets Rusticle stores, such as the backup key. It is a file in the config folder or a Docker secret, and has nothing to do with the repository password.
_Avoid_: Secret key, master key

**Settings block**:
The non-secret text Terraform prints that tells Rusticle how to reach its repositories.

**Settings copy**:
The encrypted copy of plans, general settings and protection marks that Rusticle keeps on AWS. It holds no passwords, AWS keys or webhook addresses.
_Avoid_: Settings backup, config backup, export

**Recovery**:
Setting Rusticle up again from the recovery kit and the settings copy. It brings back plans, not files; files come back through restores.
_Avoid_: Restore, import

**Recovery kit**:
The document saved during setup that holds everything except AWS keys needed to restore on a new machine.
