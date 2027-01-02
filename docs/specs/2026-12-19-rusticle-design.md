# Rusticle: design

**Status:** approved by the project owner on 2026-12-19
**Date:** 2026-12-19

Terms in this document are defined in [GLOSSARY.md](../../GLOSSARY.md). Decisions marked **(call)** were made by the author of this document and were not explicitly chosen by the project owner.

## Problem Statement

NAS owners who want cheap off-site backups can use AWS Glacier storage classes at a small fraction of normal cloud storage prices. Doing it well is hard. They must assemble AWS infrastructure, encryption, scheduling, alerting and a restore process that can take days. The general backup UIs found during research do not advertise support for thawing, locked data or restore costs.

The project starts from a working private setup made of Terraform and shell scripts. It is cheap and resists tampering, but every change means editing files, history is scattered through logs, and restoring takes expertise. Other people could not realistically adopt it.

## Solution

Rusticle is an open-source project with two parts:

1. **Terraform** that creates tamper-resistant backup storage in the user's own AWS account.
2. **One small, always-on container** with a web UI for choosing what to back up, watching runs, browsing snapshots, restoring files, and understanding storage and cost.

It runs [rustic](https://rustic.cli.rs) underneath. A repository stays readable with the plain `rustic` program, so nobody depends on Rusticle to recover data.

### Goals

- A newcomer who has an AWS account and can follow a guide gets from nothing to a first backup without editing config files on the NAS, apart from the Compose file or Unraid template.
- Backups deleted or replaced with a stolen backup key or through a compromised container stay recoverable for at least the recovery window (90 days by default).
- Idle memory is low and stays flat for months.
- Failed and missed backups are always noticed.
- Restores are understandable: what it will cost, how long it will take, and where it is now.
- After losing the NAS, the recovery kit and AWS admin access are enough to bring back plans and settings as well as files.

### Anti-goals

Any of these would make the project a failure even if its features worked:

- A backup is reported as healthy when it is not.
- The container slows or destabilises the NAS it protects.
- A user loses access to their data because Rusticle was lost or abandoned.
- Convenience features weaken the limits on the backup key.

## Approaches considered

| Approach | Trade-off | Outcome |
|---|---|---|
| **A. Go service that runs the `rustic` binary** | Run memory is freed on exit; single binary; limited to CLI output | **Chosen** by the owner, mainly for memory behaviour |
| **B. Rust service that runs the `rustic` binary** | Probably lowest idle memory; slower to build, fewer contributors | Rejected |
| **C. Rust service with `rustic_core` linked in** | Best progress detail; peak memory and leaks stay in the always-on process; unstable API | Rejected |

Node and Python were ruled out because they usually use more memory when idle. See [ADR 0001](../adr/0001-run-rustic-as-a-separate-program.md).

The project is an AWS Glacier specialist, not a general rustic UI and not a contribution to an existing one. See [ADR 0002](../adr/0002-aws-glacier-only.md).

Two further choices by the owner are recorded with their alternatives in decision records: one storage class per plan ([ADR 0005](../adr/0005-one-repository-per-storage-class.md)), and an encrypted settings copy in its own bucket ([ADR 0006](../adr/0006-keep-settings-in-their-own-bucket.md)).

## User Stories

### Setting up AWS

1. As a newcomer, I want to create all AWS resources with one `terraform apply` from my computer, so that I don't need to set up CI or remote state first.
2. As a newcomer, I want Terraform to prepare every supported storage class at once, so that I never have to rerun it to start using another one.
3. As a newcomer, I want Terraform to print one non-secret settings block, so that I can paste it into Rusticle.
4. As a newcomer, I want Terraform to print the exact commands for creating AWS keys, so that secrets never enter Terraform state.
5. As an advanced user, I want a guide for remote state and a GitHub Actions pipeline, so that I can manage the infrastructure the way I manage everything else.
6. As an AWS user, I want a monthly budget alert, so that a mistake doesn't become a large bill.
7. As an AWS user, I want storage classes I don't use to hold no data, so that preparing them adds no storage charge.

### First start

8. As a NAS owner, I want to install with a Compose file or an Unraid template, so that it fits how I run other containers.
9. As a NAS owner, I want first-time setup to need a one-time code from the container log, so that nobody else on my network can claim it.
10. As a NAS owner, I want to set an admin password during setup, so that the UI is never open.
11. As a NAS owner, I want to paste the settings block and backup key and have the connection tested, so that I find mistakes immediately.
12. As a NAS owner, I want Rusticle to check that the backup key is suitably limited, so that I don't store an admin key by accident.
13. As a new user, I want Rusticle to generate a strong repository password, so that I don't choose a weak one.
14. As a new user, I want to save a recovery kit and confirm I have it before the first backup, so that losing the NAS doesn't mean losing the data.
15. As an existing rustic user, I want to connect the repository I already have on compatible infrastructure, so that I avoid uploading everything again.
16. As an existing user, I want my old snapshots to appear and remain restorable, so that I keep my history.

### Plans and backups

17. As a NAS owner, I want to pick folders from the sources I mounted, so that I don't have to type paths.
18. As a NAS owner, I want the folder picker to explain how to mount a missing folder, so that I'm not stuck when it isn't listed.
19. As a NAS owner, I want to exclude files and folders by pattern, so that caches and temporary files aren't stored.
20. As a NAS owner, I want Rusticle's own cache excluded automatically, so that it doesn't back itself up in circles.
21. As a NAS owner, I want several plans with their own schedules, so that appdata runs nightly and photos weekly.
22. As a NAS owner, I want to choose a storage class for each plan, so that photos can use Deep Archive while appdata uses Instant Retrieval.
23. As a new user, I want each storage class explained by cost, restore wait, minimum charge and typical use, so that I can choose without knowing AWS.
24. As a NAS owner, I want to move a subfolder to its own plan in one action, so that large media inside appdata can use a cheaper class.
25. As a NAS owner, I want to change a plan's storage class after seeing what uploading everything again involves, so that an early choice isn't permanent.
26. As a NAS owner, I want to be offered deletion of the old snapshots once the new class has a successful backup, so that I don't keep paying for two copies by accident.
27. As a NAS owner, I want to set retention per plan with sensible defaults, so that history is kept for as long as it matters.
28. As a NAS owner, I want a warning when all of a plan's retention rules end before the storage class's minimum, so that I understand it won't save money.
29. As a NAS owner, I want to back up immediately, so that I can protect a change before I make it.
30. As a NAS owner, I want to disable a plan without deleting it, so that it stops running until I enable it again.
31. As a NAS owner, I want to delete a plan and choose what happens to its snapshots, so that nothing disappears by surprise.
32. As someone running databases, I want to choose containers to stop during a backup, so that their files are copied in a consistent state.
33. As someone running sidecar containers, I want them restarted in the right order, so that services sharing a network come back correctly.
34. As someone using container stopping, I want containers restarted even if the backup fails or Rusticle crashes, so that a backup never causes a lasting outage.
35. As someone using container stopping, I want a limit on how long containers stay down, so that a long first upload doesn't become a long outage.
36. As a security-conscious user, I want Docker access off by default, so that Rusticle has no control over my NAS unless I grant it.
37. As a NAS owner, I want a plan whose source is missing or empty to fail loudly, and a large drop in files to be flagged, so that an unmounted disk isn't recorded as a good backup.

### Watching it work

38. As a NAS owner, I want an overview of each plan's last and next run and anything needing attention, so that one glance tells me whether I'm protected.
39. As a NAS owner, I want live progress for the current run, so that I know how long the first upload will take.
40. As a NAS owner, I want to cancel a run, so that I can free up bandwidth.
41. As a NAS owner, I want to limit upload speed, so that a long first upload doesn't take over my internet connection.
42. As a NAS owner, I want to see queued runs and what they're waiting for, so that a delayed run isn't a mystery.
43. As a NAS owner, I want missed, interrupted and failed runs to catch up by themselves, except for plans that stop containers, so that a restart or network fault doesn't cost me a week of protection.
44. As a NAS owner, I want run history with result, duration, data added and log, so that I can investigate problems.
45. As a NAS owner, I want unreadable files reported as a warning with the file names, so that a partial backup doesn't look complete.

### Snapshots

46. As a NAS owner, I want to list snapshots by plan and date, so that I can find the right moment.
47. As a NAS owner, I want to browse a snapshot's folders without a restore key or AWS retrieval charges, so that looking costs nothing.
48. As a NAS owner, I want to compare two snapshots, so that I can see what was added, changed or removed.
49. As a NAS owner, I want to protect a snapshot, so that retention never removes it.
50. As a NAS owner, I want to delete a snapshot after being told how long AWS keeps billing for its data, so that I don't expect immediate savings.
51. As an existing user, I want unassigned snapshots to be left alone unless I act on them, so that connecting Rusticle never deletes history.

### Restoring

52. As a NAS owner, I want to restore a whole snapshot or selected files and folders, so that I only retrieve what I need.
53. As a NAS owner, I want to see estimated cost, wait and space needed before I commit, so that I'm not surprised.
54. As a NAS owner, I want to choose between the retrieval speeds my storage class offers, so that I can trade money for time.
55. As a NAS owner, I want to be told exactly how to create and later delete a restore key, so that I can follow the safe process under stress.
56. As a NAS owner, I want restores written to a new subfolder of the restore folder, so that live data can't be overwritten.
57. As a NAS owner, I want to see thaw progress and an estimated finish, so that I can plan around a wait of many hours.
58. As a NAS owner, I want a notification when a restore finishes or needs me, so that I don't have to keep checking.
59. As a NAS owner, I want a restore to keep thawing through a container restart and ask for the key again only when it needs it, so that a 40-hour wait isn't wasted.
60. As a NAS owner, I want backups to keep running while a restore thaws, so that I stay protected.
61. As someone who lost their NAS, I want to use the recovery kit on a new machine, so that I can get my data back.
62. As someone who no longer wants Rusticle, I want documented steps and a standalone thaw script for restoring with plain rustic, so that I'm never locked in.

### Storage, maintenance and alerts

63. As a NAS owner, I want to see repository size over time, so that I can spot unexpected growth.
64. As a NAS owner, I want size and cost broken down by storage class, so that I can see whether each plan is in the right one.
65. As a NAS owner, I want to see billed size next to it with the difference explained, so that my AWS bill makes sense.
66. As a NAS owner, I want an estimated monthly cost, so that I don't need the AWS console.
67. As a NAS owner, I want maintenance to run weekly by itself with visible results, so that the repository stays healthy.
68. As a NAS owner, I want an alert when a run fails or is late, for each plan separately, so that one healthy plan doesn't hide a broken one.
69. As a NAS owner, I want alerts by AWS email and optionally by webhook, so that they reach me where I look.
70. As a NAS owner, I want AWS to alert me when the NAS itself is dead, so that silence is never mistaken for success.
71. As a NAS owner, I want to send a test alert, so that I know the path works before I need it.
72. As a NAS owner, I want an alert on unusual mass deletion, so that I can react to a stolen key.
73. As an AWS admin, I want to roll my stored backups back to a chosen time, so that I can undo damage done with a stolen key.

### Running it long term

74. As a NAS owner, I want idle memory to stay low and flat, so that I can forget the container is there.
75. As a NAS owner, I want old logs trimmed automatically, so that the config folder doesn't grow forever.
76. As a NAS owner, I want upgrades to migrate my settings safely, so that updating isn't risky.
77. As a NAS owner, I want to change my admin password, and reset it from the command line if I forget it, so that I'm not locked out.
78. As a NAS owner, I want to replace the backup key in the UI, so that I can rotate it.
79. As a privacy-conscious user, I want no telemetry, so that the app talks only to AWS and the webhooks I configure.
80. As a contributor, I want to run and test the app without an AWS account, so that I can contribute cheaply.

### Recovering plans and settings

81. As a NAS owner, I want my plans and settings copied to AWS after every change, so that I never have to remember to export them.
82. As someone who lost their NAS, I want to recover my plans and settings with the recovery kit and a new backup key, so that I don't rebuild them from memory.
83. As someone whose config folder was lost or damaged, I want the same recovery to work while my files are intact, so that I'm running again quickly.
84. As someone moving to a new NAS, I want the old install to stop itself once the new one takes over, so that two installs never run the same plans.
85. As someone recovering, I want each plan to reconnect to its existing snapshots and protection marks, so that history continues and protected snapshots stay safe.
86. As someone recovering, I want plans to stay paused until I resume them, so that empty or half-restored folders aren't recorded as good backups.
87. As someone recovering, I want a checklist of every plan and remaining step, so that I can follow the process under stress.
88. As someone resuming a plan, I want to be warned if many files are missing compared with the latest snapshot, so that I notice an incomplete restore.
89. As a NAS owner, I want to see which folders and file types take the most space in a snapshot, so that I know why a plan is so big.

## Implementation Decisions

### Shape of the system

- A single Go binary serves an HTTP API and prebuilt static UI files. It runs the scheduler and starts `rustic` as a child process for each run that needs it. At idle, no child process exists.
- The image contains that binary and a checksum-verified `rustic`, pinned to at least 0.12. That version added the detailed JSON file listing this design uses, and fixes a data-loss bug when several prunes and backups overlap.
- Images are built for amd64 and arm64 and published to GitHub Container Registry. **(call)**
- SQLite and the rustic cache live in one mounted config folder. Sources mount read-only under `/source`, which keeps paths compatible with existing snapshots. The restore folder mounts at `/restore`. **(call on paths)**
- The container runs as root so it can read every source file and restore ownership, with Linux capabilities it does not need removed. **(call)**

### Main modules

| Module | Responsibility |
|---|---|
| Repository engine | The only code that knows rustic's command line and output. Offers backup, list, browse, apply retention, prune, check, size, pack list and restore |
| Run coordinator | Owns the saved state of every kind of run. Queues runs, enforces which may overlap, records results, and handles retry, cancel, stalls and crash recovery |
| Scheduler | Decides when plans and maintenance are due, and which are late |
| Restore manager | Supplies the steps of a restore run: estimate, key, thaw, download and finish |
| AWS gateway | Thaw requests and status, billed size, bucket and alarm settings, alert email, key checks |
| Container control | Optional. Supplies the run steps that stop and restart other containers |
| Vault | Encrypts and decrypts stored secrets |
| Settings keeper | Saves the settings copy, checks which install is active, and applies the copy during recovery |
| Notifier | Sends alerts and records whether they were delivered |

### Data model

- A **repository** has one storage class and its own hot and cold buckets. An install has at most one repository per storage class, so up to three.
- All repositories in an install share one backup key, one restore key and one repository password. A connected existing repository keeps its own password, so passwords are stored per repository.
- A repository is created when a plan first uses its storage class. Until then, its buckets stay empty.
- Every repository is created with `rustic init --set-datapack-size-limit 32MiB`, whether or not an upload limit is set. Without it, packs grow with the repository until they no longer fit the upload limit's burst. [Pack sizes](../research/s3-test-server.md#pack-sizes-throttle) explains the value. A connected existing repository may lack this limit, so its packs can outgrow the burst and make backups with an upload limit fail. How to handle that is still open, for [#34](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/34).
- Data is never deduplicated between repositories.
- The UI talks about storage classes. Repositories appear only in advanced details, the recovery kit and the recovery documentation. **(call)**
- A plan's snapshots are identified by a stable label that Rusticle sets. Renaming a plan does not change it. Backups and retention group snapshots by this label alone. rustic's default also groups by host and folders, so editing a plan's folders would split its history.
- The snapshot host name is a fixed setting, never the container's own name. When connecting an existing repository, it is copied from the latest snapshot.
- The repository is the source of truth for snapshots. The database only caches them.
- Pages read only the local database, and show how old cached data is. Opening a page never starts rustic or calls AWS, because each rustic start used 170 to 300 MB in tests. The snapshot list refreshes after each run, AWS values refresh daily, and the user can refresh both. The first time a snapshot's files are opened is the one exception.
- Protection is stored in the database and the settings copy, not by rewriting the snapshot. Rewriting would leave locked leftovers on AWS, and the new snapshot object would falsely satisfy the missed-backup alarm. **(call)**
- If the database is lost, [recovery](#recovery) brings back plans, settings and protection marks from the settings copy. Run history and size history are not recovered.
- If there is no usable settings copy, existing snapshots become unassigned after reconnecting and are therefore never deleted automatically. Plans and protection marks must then be recreated. **(call)**

### Which runs may overlap

Across the whole install:

| | Backup | Maintenance or deletion | Restore |
|---|---|---|---|
| **Backup** | Queue | Queue | Allowed |
| **Maintenance or deletion** | Queue | Queue | Same storage class: wait once the restore has started thawing. Other classes: allowed **(call)** |
| **Restore** | Allowed | Same storage class: wait. Other classes: allowed **(call)** | Thaw together, download one at a time |

- Backups and maintenance share one queue, so at most one of them runs at a time, whatever their storage classes. This limits load and peak memory on the NAS.
- A long first upload therefore delays every other plan. The UI warns about this before a large first backup, suggests running small plans first, and names the blocking run wherever a plan is shown as waiting or late. **(call)**
- A snapshot is only written when a backup ends, so a first upload longer than the missed-backup window also sets off the AWS missed-backup alarm. The owner accepted this to keep one queue. The same warning says so.
- A plan already queued is not queued twice. **(call)**
- A restore waiting for its first key blocks nothing. It blocks maintenance and deletion in its storage class from its first thaw request, or from the start of the download for Instant Retrieval, until it ends. Overdue maintenance is shown as needing attention with the reason.
- Several restores may thaw at once, so recovering many plans doesn't mean one long thaw after another. Their downloads run one at a time, and the UI shows which restore a thawed one is waiting for.
- If maintenance or deletion ran after the estimate, the estimate is redone and the user confirms it again. If the snapshot is gone, the restore fails before any thaw cost.
- Opening a snapshot, refreshing the snapshot list and estimating a restore also start rustic, but only to read. One such process may run at a time beside other runs, and further requests wait for it. If the memory limit has no room for it beside a backup and a restore download, it waits for one of them to finish.
- If the container stops during a backup or maintenance, the run is marked interrupted and an alert is sent on the next start.
- **Failed writes.** A run starts only once its record is saved. If the database can't be written during a run, for example because the config folder is full, Rusticle restarts any containers it stopped, reports itself unhealthy and sends the alert without needing the database. The run is never shown as successful.
- **Catching up.** Interrupted and missed backups and maintenance are queued at startup, once each however many were missed. Failed ones are retried up to three times with increasing delays. The failure shows in the UI at once, and the alert is sent when no retries remain. Plans that stop containers are never retried or caught up outside their schedule, so nothing goes down in the daytime.
- Retries are skipped when they can't help, such as a missing source or a rejected key. Cancelled runs and restores are never retried automatically. **(call)**
- **Stalled runs.** A run that shows no progress for an hour triggers an alert, because it blocks the queue. It is not stopped automatically. **(call on the hour and on not stopping it)**
- A run uses its plan's settings as they were when it started. Later edits apply to the next run. A plan can't be deleted while it is running.

### Backups

- A plan's folders are backed up as one snapshot per run.
- **A backup succeeds only if its new snapshot exists in the repository.** An exit code is not enough: rustic 0.12.0 exits with 0 when it is stopped partway.
- One upload speed limit applies to the whole install and is off by default. A change applies from the next run. rustic runs at low CPU and disk priority.
- The limit is passed to rustic as `throttle = "<rate>,64MiB"` in `[repository.options-cold]`, so uploads to the hot bucket aren't limited. The second value is the burst: how much may go out at full speed at the start and after a pause. It is fixed, and must stay larger than the largest object rustic uploads, or the backup fails. That is about 40.5 MiB for data packs. A file of more than about 1.6 TiB, or about a million files directly in one folder, can exceed it.
- New plans default to nightly, keeping 7 daily, 4 weekly, 12 monthly and 3 yearly snapshots. The short-retention warning appears only when no rule keeps snapshots as long as the storage class's minimum, so these defaults don't trigger it.
- A disabled plan runs no scheduled backups and no retention, so turning a plan off never removes its snapshots. Maintenance still prunes and checks its repository.
- A run ends as succeeded, succeeded with warnings (some files unreadable, a large drop in files, or containers restarted before the backup finished), failed, cancelled, skipped or interrupted. Warnings trigger an alert. **(call)**
- A plan fails before starting if any chosen folder is missing, or is empty when the previous snapshot had files in it. The user can override the empty check for one run. **(call)**
- **Large drop in files.** After each backup, file count and total size are compared with the plan's last snapshot that passed this check. If much is missing, for example because one disk or nested mount is absent, the run ends with a warning and the plan's retention stops. It continues when the user confirms the drop or a later backup passes. The first backup after the plan's folders or exclusions change, including when a pending exclusion takes effect, is not compared and becomes the new reference. **(call on the reference)**
- Schedules use the container's configured time zone.

### Storage class per plan

- Every plan has exactly one storage class: Glacier Instant Retrieval, Glacier Flexible Retrieval or Glacier Deep Archive. The user must choose; nothing is preselected.
- Each choice shows estimated storage cost, restore wait, restore cost, minimum charge and an example of what suits it.
- **Moving a subfolder to its own plan** creates a second plan for that folder and a pending exclusion on the first, as one change that either fully applies or doesn't. The first plan keeps backing up the folder until the new plan's first successful backup, and then the exclusion takes effect. A run with warnings doesn't count. Files that change in between are stored twice for a while. The UI shows the exclusion as pending, and deleting the new plan before then cancels it. The user chooses the new plan's class. Other settings are copied and can be edited. Existing snapshots are not changed. **(call on details)**
- The two plans take separate snapshots at different times. The UI says so, because files that must match each other, such as a database and its data, belong in one plan. **(call)**
- **Changing a plan's class** first shows the amount to upload again and the estimated cost, and says that the old data remains billed. The next backup goes to the new class. The UI warns that the plan has no new snapshots until that upload finishes.
- After the first successful backup in the new class, Rusticle asks whether to delete the plan's old snapshots. It never deletes them without an answer. A run with warnings does not trigger the question. **(call on warnings)**
- Old snapshots that are kept stay in the plan's history and can be browsed and restored. Retention skips them, because a rule such as "keep the last 7" would otherwise keep the final ones forever without saying so. They stay until the user deletes them, and the UI keeps showing their size. **(call)**

### Stopping containers

- Off unless the user supplies a Docker endpoint. Documentation recommends a restricted socket proxy over the raw socket.
- Each plan lists the containers to stop. Only containers that were running are stopped, dependents first, and they are restarted in reverse order. Containers sharing another's network count as dependents.
- The list of stopped containers is saved before the first one is stopped. If it can't be saved, none are stopped. After a crash, Rusticle restarts them on startup before doing anything else.
- On a normal shutdown, such as an image update, Rusticle stops rustic, restarts the containers and then exits. The run is marked interrupted. The Compose example and Unraid template set a stop timeout long enough for this, because Docker's default is 10 seconds.
- Rusticle never offers to stop itself, and warns about stopping its socket proxy.
- **Late starts.** Each plan that stops containers says what happens if another backup is running at its time. By default, it waits for up to 5 minutes and then skips to its next time, so nothing goes down in the daytime. The user can choose that it waits and runs late instead. This applies only to scheduled starts; a backup that the user starts always waits for its turn. A skipped backup is listed in the run history with the reason, and the plan's late alert still applies. Plans that stop containers are queued before others that are due at the same time.
- If Rusticle stops while such a plan waits, the plan doesn't catch up, whatever the choice is. It is recorded as skipped, unless Rusticle is back within those 5 minutes. A backup that the user started stays in the queue.
- Each plan has a limit on how long containers stay stopped, two hours by default. When it is reached, the containers restart and the backup carries on. The run then ends as succeeded with warnings, because files may have changed while being copied.
- Otherwise containers restart as soon as the backup ends, before any other queued run. A container that fails to restart triggers an alert.

### Maintenance

- Weekly by default, for each repository in use, one after another: look for overwritten files, apply each plan's retention, remove unused data, then check integrity. A failure stops the remaining steps for that repository but not for the others. **(call)**
- **Overwritten files.** Apart from the config file, the names of repository files come from their contents, so a file should never be replaced by a different one. Maintenance lists object versions in the hot and cold buckets. If a file's current version differs in size or checksum from its oldest remaining version, the run fails, the repository is shown as unhealthy and the alert links to the rollback guide. An identical upload sent again doesn't count. This catches a stolen key, not a compromised container.
- Pruning keeps data packs that are less than 30 days old and in a saved index. Otherwise it discards the progress of an interrupted upload: in a test with rustic 0.12.0, the next backup then uploaded everything again. Packs missing from the index are deleted whatever their age, which loses no progress because rustic can't reuse them. Some unused data is billed a little longer as a result.
- A first upload can last longer than those 30 days. Pruning is therefore skipped in a storage class while an enabled plan there has an interrupted, failed or cancelled backup with no later success. The other steps still run. The UI shows the skip and its reason, and the user can prune anyway after a warning. **(call on cancelled backups)**
- rustic first marks unused packs and deletes them in a later prune. Space is therefore released at least one maintenance run after a snapshot is deleted, and the UI's dates allow for that.
- When a deletion is likely to exceed the mass-deletion alarm's threshold, the UI says that the alarm will probably follow, and when.
- Because the backup key cannot read archived data, partly used data packs are not repacked, and the check covers structure and metadata rather than archived file contents. The UI must say so plainly. The unused amount left in those packs is recorded after each maintenance run.
- Unassigned snapshots are never removed by maintenance. The user can delete them by hand.
- Deleted data is billed until its lock has ended and the recovery window after deletion has passed, whichever is later. The UI uses this rule wherever it explains deletion or billed size.
- Deleting a plan asks whether to keep its snapshots, which become unassigned, or delete them.

### Restores

A restore moves through these states:

```text
estimating -> awaiting key -> thawing -> downloading -> finished
                   ^             |            |
                   +- key needed +------------+
any state -> cancelled or failed
```

- **After a restart.** Thaw progress is checked with the backup key, so a thaw whose requests were all sent carries on without the restore key. Rusticle asks for the key again when the download can start, when the thaw window needs extending, or when some requests were not sent. A restart during the download asks for it at once.

- rustic's dry run supplies the exact list of packs needed, using only the backup key. It needs the `--dry-run-warmup` option and a small helper command that records the list.
- Estimates count whole packs, because AWS thaws whole packs. One folder's files can be spread over many packs, so a partial restore can thaw much more than its own size.
- The estimate covers retrieval, requests, temporary storage and data transfer out, plus wait and disk space. Data transfer usually dominates.
- **Thaws are managed by the app**, as described in [ADR 0004](../adr/0004-manage-thaws-in-the-app.md). All packs are requested at the start, with a limited number of requests in parallel that slows down when AWS throttles them. After a restart, only packs not yet requested are requested. Progress is polled through object listings, and rustic starts only when every pack is readable. Direct requests replace the predecessor's Batch Operations job, SQS queue, batch role and restore-work bucket, as the owner chose.
- The thaw window is set per restore from the estimated download time plus a safety margin, and can be changed. Before the download starts, and again after a restart, Rusticle checks that the window is still long enough and requests an extension if not, which needs the restore key. **(call)** The window allows for time spent waiting for other downloads.
- While Rusticle holds the restore key, it compares the time left with the download queue and actual speed, and extends the window before it runs out. The UI shows the added cost.
- **Abandoned restores.** If the thaw window closes while a restore waits for a key, the restore fails with that reason and stops blocking maintenance. Where no window is open, as with Instant Retrieval, the limit is 7 days. A reminder is sent beforehand. Files already downloaded are kept. A restore that hasn't started thawing or downloading blocks nothing and has no limit. **(call on the 7 days)**
- Glacier Instant Retrieval skips the thaw.
- A restore reads one snapshot, so it covers one plan and one storage class. Folders split between plans need separate restores. **(call)**
- The same restore key works for every storage class.
- The restore key is held only in memory and passed to rustic through its environment. It is never written to the database or logs. On finish or cancel it is discarded, and the user is reminded to delete it in AWS.
- **A download is finished only if rustic exits with 0 and prints `restore done`.** An exit code is not enough: rustic 0.12.0 also exits with 0 when a restore is stopped partway.
- Each restore writes to a new subfolder named after the plan and time. A resumed restore continues in the same subfolder.
- Cancelling keeps files already downloaded and explains that thaw charges already incurred cannot be undone.

### Settings copy

- Rusticle saves an encrypted settings copy to the settings bucket after every change to plans, general settings or protection marks, and at each startup once the active-install check passes. Changes made close together may share one save. **(call)**
- It holds everything needed to continue each plan: the stable snapshot label, folders, exclusions, schedule, retention, storage class, containers to stop, their time limit and what happens at a late start, any pending exclusion, any unanswered question about old snapshots, and any unconfirmed drop in files. It also holds the snapshot host name, time zone, upload limit, Docker endpoint, maintenance schedule, protection marks, the active install's identity, an ID unique to each save, and the time it was saved.
- It never holds the repository password, AWS keys, webhook addresses, the admin password, run history or size history.
- It uses authenticated encryption with a key derived from the install's repository password. A connected existing repository's own password is not used for this. **(call)**
- A failed save never blocks the change or a backup. It is retried, and an alert is sent after an hour of failed saves, or at once if something else changed the copy. The overview shows when the last good copy was saved, and warns when it is behind. **(call)**
- Saves use S3 conditional writes, so a save succeeds only if the copy hasn't changed since Rusticle last read it. Otherwise Rusticle checks again that it is the active install. An old install can therefore never overwrite a takeover.
- If the copy was deleted from AWS, Rusticle saves a new one, because there is nothing to overwrite.
- The format is versioned. An older Rusticle refuses a newer copy and names the version needed. **(call)** Every release can read every earlier released format of the settings copy, settings block and recovery kit, because a kit may be years old when it is needed.

### Recovery

Recovery covers a lost NAS, a lost or damaged config folder, and a planned move to a new NAS.

1. Setup first checks AWS for a settings copy and existing repositories, then allows only the choices that fit, so a second active install or repository password is never created by mistake. **(call)**
   - **New:** neither exists.
   - **Connect existing:** a repository exists but no settings copy does. If a settings copy exists but is unusable, this is allowed after the user confirms replacing it. If the user has a recovery kit, its repository password is used again.
   - **Recover:** a settings copy exists.
2. The user enters the settings block and repository password from the recovery kit, plus a new backup key. A connected existing repository's password is entered too. Rusticle checks that every password opens its repository. Decrypting the settings copy proves the install's own password, even if no repository exists yet.
3. Rusticle shows when the copy was saved and which plans it holds. Nothing changes until the user confirms.
4. Confirming makes this the active install and saves a new settings copy that says so.
5. Plans return paused, with their snapshots and protection marks attached. The recovery checklist opens.

**One active install**

- Before each backup, maintenance or deletion run, and before saving a settings copy, Rusticle checks that it is still the active install. If it isn't, it stops, explains why and sends an alert. Restores stay allowed, because they don't change the repository. **(call on restores)**
- A run already in progress at takeover is not stopped. The UI therefore tells anyone moving to a new NAS to let runs finish on the old one first. **(call)**
- If the check can't be completed, or the copy isn't authentic, backups continue and an alert is sent, but maintenance, deletion and settings saves wait. An invalid copy never counts as a takeover. **(call)**
- **Copied or restored config folder.** Such a folder carries the same install identity, so identity alone can't reveal a second install or outdated settings. Rusticle therefore records each save's ID locally before sending it. If the copy on AWS is neither its last confirmed save nor one it was still sending, backups continue and an alert is sent, but maintenance, deletion and settings saves wait. The user then chooses this install's settings or the ones on AWS. Either choice gives this install a new identity, so any other install using the old one stops. The startup save makes a second install show up even if nobody changes a setting.
- To clear an invalid copy, the admin confirms replacing it with this install's settings, after a warning not to do so if another install has taken over. Versioning keeps the invalid copy for the recovery window.
- The guide also tells the user to delete the old backup key, immediately if the NAS was stolen. That is the only stop AWS itself enforces.
- An old install can become active again only by going through recovery. **(call)**

**Paused plans**

- A recovered plan runs no backups and no retention until the user resumes it. Maintenance still prunes and checks its repository. **(call on maintenance)**
- Paused plans show as needing attention, never as healthy. A daily reminder replaces their late-plan alerts. The AWS missed-backup alarm is unaffected and may stay on until a backup succeeds. **(call)**
- Resuming scans the plan's folders and compares file count and total size, after exclusions, with the latest snapshot, using the same threshold as the [check after each backup](#backups). If much is missing, Rusticle warns, but the user can continue.
- A plan can't resume while one of its folders is missing. The user can mount the folder or edit the plan. **(call)**

**Checklist**

- For each plan, it shows the latest snapshot, restore status, missing folders, missing containers and a resume button. The user can choose an earlier snapshot, for example if the latest one contains damaged files.
- Restores use the normal process, into the restore folder. Several can thaw together, and they download one at a time. The user moves the files into place.
- It also covers setting up webhooks again, checking that the recovered Docker endpoint answers, sending a test alert, and deleting the restore key and old backup key.
- It stays available until every plan is resumed, disabled or deleted, and survives a restart. **(call)**

### Browsing snapshots

- Browsing uses metadata in the hot bucket and the local cache, so it needs no restore key.
- The first time a snapshot is opened, its file listing is streamed to a temporary store on disk. Browsing and comparison read from there, so large listings never sit in memory. The store has a size limit and evicts the least recently used snapshot. **(call)**
- Comparison uses path, size and modification time, not file contents. **(call)**
- A size breakdown shows which folders and file types take the most space in a snapshot. It uses file sizes, not stored or billed size, and reads from the same temporary store, so it needs no restore key. It is also available as a table. **(call on details)**

### Storage and cost

- Repository size is recorded after each backup and maintenance run. Sizes and costs are shown per storage class and in total. Billed size comes daily from AWS storage metrics. The explanation of the difference lists locked data, data awaiting expiry, and unused data in partly used packs separately.
- The lock length, recovery window, missed-backup window and mass-deletion threshold are read from AWS, not copied into the settings block, so they stay correct when Terraform changes. If a read fails, the UI shows the last known value and its date.
- These reads, the alarm check and the listing of object versions need extra read-only permissions on the backup identity. They give no access to stored data and no ability to change settings.
- Costs use AWS prices bundled with each release and are always labelled as estimates, with the date of the prices. Regions without bundled prices show sizes but no costs.

### Security

- Secrets (repository password, backup key, webhook addresses) are encrypted in SQLite with authenticated encryption.
- The encryption key is a generated file in the config folder that only root can read, or is supplied as a Docker secret. Documentation states the limit plainly: with the default, anyone who copies the whole config folder can decrypt the secrets.
- There is one admin account. Passwords are stored with a slow hash whose memory use fits the memory budget. Login attempts are rate limited.
- Until setup is complete, only the setup flow is available, and it needs the one-time code from the container log.
- The UI works over plain HTTP on a local network, with a clear warning that is repeated where the restore key is entered. HTTPS is provided by the user's reverse proxy and recommended in the docs, which also say never to expose the app to the internet.
- Session cookies are always hidden from scripts and limited to the same site. Over HTTPS they are also marked secure. Proxy headers are trusted only from proxies the user configures. Requests that change state are protected against cross-site forgery.
- The recovery kit contains the repository password, settings block and restore instructions for every storage class, including unused ones, so starting to use another class doesn't make it outdated. If an existing repository is connected, its password is included too. It contains no AWS keys, but gives the steps for creating new ones. It also explains recovery, and warns against keeping the kit or the AWS login only on the NAS, including in a password manager hosted there. It can be downloaded again after re-entering the admin password. **(call)**
- The backup key can read one object in each cold bucket: `config`, at the top of the bucket. `rustic init` checks for it before creating a repository. It holds the repository's encrypted settings and no backed-up data. Every other cold object is explicitly denied.
- The check that a backup key is suitably limited uses only harmless requests, such as thawing an object that doesn't exist. Reading is only tried on an archived object that exists, so not during setup, because AWS tells any key that may list a bucket that a missing object doesn't exist. That object must not be `config`, which the key may read. Permission to change an object's lock isn't checked, because AWS answers that a missing object doesn't exist whether or not the key may do it. `simulate-policies.sh` covers it.
- AWS secrets and passwords never appear in command arguments, logs or API responses.

### Alerts

- Events: failed run, run with warnings, interrupted run, stalled run, late plan, overdue maintenance, overwritten backup files, container restart failure, database not writable, settings copy not saved, copied or restored config folder, another install took over, missed-backup alarm off or its email unconfirmed, recovered plans still paused, and a restore that finished, failed or needs a key.
- A plan is late when no backup has succeeded within its expected interval plus a grace period. A run with warnings counts as a success here. **(call)**
- Alerts go to AWS email through the existing topic design, and optionally to one webhook with a documented JSON body.
- Delivery failures are shown in the UI. Repeated alerts for the same continuing problem are limited. **(call)**
- AWS itself alerts when no snapshot arrives from any plan, in any storage class, within a set window. This one shared alarm is the backstop for a dead NAS. It doesn't notice when only one class stops; Rusticle's late-plan alerts cover that. CloudWatch limits that window to 7 days, so the UI warns if no enabled plan runs often enough to satisfy it.
- From the first successful backup, the overview shows the install as needing attention until the missed-backup alarm is on and its email address is confirmed. This is checked again daily, so an alarm that is turned off later is noticed.

### Terraform

- A reusable module creates the buckets for one repository. The example configuration calls it once for each of the three storage classes, so using another class never needs a Terraform change.
- The settings bucket, backup identity, restore identity, alert topic, missed-backup alarm, mass-deletion alarm and budget are created once and shared. **(call on the mass-deletion alarm)**
- The settings bucket uses immediately readable storage, versioning, HTTPS-only access, no public access and the same recovery window. It has no Object Lock, and the missed-backup alarm ignores it. The backup identity can read and write the settings copy but can't permanently delete any version. **(call)**
- The identity policies cover all three sets of buckets, and the backup identity's also covers the settings bucket. They use managed policies, because AWS limits a user's inline policies to 2,048 characters. **(call)**
- The backup identity is refused an upload that names a storage class other than its bucket's: the repository's own class in a cold bucket, and `STANDARD` in the hot and settings buckets. Otherwise a stolen backup key could upload a hot file or the settings copy again, unchanged, in an archive class, where backups, restores and recovery can't read it without a thaw. Uploads that name no class are allowed, because the parts of a multipart upload never name one.
- The security design carries over: versioning, Object Lock in governance mode for the storage class's minimum duration, expiry of deleted and replaced versions after an adjustable recovery window of 90 days by default, HTTPS-only access to the buckets, no public access, separate backup and restore identities, a guard against changing storage class, and alarms for missed backups, mass deletion and budget.
- The security guide states what the mass-deletion alarm misses: slow deletion below the threshold, and overwritten files, which create no delete marker and are found only by weekly maintenance. If the container itself is compromised, neither check can be relied on. Data whose lock has ended is protected only by the recovery window.
- **Rollback script.** An AWS admin runs it on their own computer, never in the container. It returns the hot, cold and settings buckets to a chosen time and shows a preview first. It removes later delete markers and hides files created after that time, including later snapshots, without destroying them. In the hot and settings buckets, overwritten files are copied back from their older version. Archived files can't be copied without a thaw, so in the cold buckets the script permanently deletes only the newer versions that cover an older one. That needs the admin's permission to bypass the lock, and the preview lists every such version. The guide starts with disabling the stolen key and ends with clearing the local cache and checking the repository. **(call on details)**
- **Thaw script.** A standalone script takes rustic's pack list, requests the thaws under the same limits as the app, and reports when everything is readable. With it, plain rustic can restore from every storage class without Rusticle. Its text is included in the recovery kit. **(call on the kit)**
- Local state is the default. Remote state and the GitHub Actions pipeline move to an optional guide with working examples.
- Region has no default and must be chosen. **(call)**
- The missed-backup alarm starts disabled. The setup guide ends by enabling it after the first backup.
- The settings block is versioned JSON holding a list of repositories, the settings bucket and, optionally, the names of the two AWS users, which the recovery kit needs for its key commands. A block without them means the default names. Rusticle rejects versions it does not understand.
- Names can be overridden so an existing deployment can adopt the module. The existing repository takes the place of its storage class, and the other two and the settings bucket are created new. A guide covers moving its Terraform state, and requires a plan showing no bucket replacement before applying.

### Low memory

- **Target: under 50 MB of resident memory at idle**, measured for the service process after it has completed runs and served the UI. This is an estimate to be confirmed early in the build. If it can't be met, return to the owner.
- rustic's memory during a run is separate, depends on repository size, and is documented. In tests on a Mac with local storage, peak memory was 168 to 203 MB for 50,000 small files and 235 to 296 MB for 200,000. rustic's chunks average 1 MiB, so 10 TB is about 10 million of them. With rustic 0.12.0, memory grew in a straight line with the number of chunks, by about 176 to 225 bytes per chunk up to 10 million, and by about 140 bytes per file above 100,000 files for restores and estimates. See [rustic's memory](../research/rustic-memory.md).
- The Compose example sets a 2 GB container memory limit. It was measured to hold for a repository of up to about 1 million chunks (about 1 TB), with a backup, a restore and a read-only process running together. Larger repositories need about 3 GB at 3 million chunks and about 6 GB at 10 million; both are extrapolated. The docs give the limit needed for each repository size. If memory runs out, Linux may kill any rustic process with SIGKILL, so it gives no exit code of its own, and the run reports a probable out-of-memory failure. Which process is killed was not predictable in tests.
- Logs, listings and API results are streamed or paged, and caches and queues have fixed limits.
- Live updates stop when no browser is connected.
- Between scheduled work, such as runs and the daily AWS refresh, nothing is written to disk, so NAS drives can sleep.
- The UI shows the disk space used by rustic's cache, which Rusticle's own limits don't cover.

### Running and releasing

- Database migrations run at startup after making a copy of the database. Starting an older version on a newer database is refused with a clear message. **(call)**
- Run history is kept for a year and full logs for 30 days. Size history is kept indefinitely because it is small. **(call)**
- A health endpoint supports Docker health checks.
- The first release series is marked beta until an actual large restore from Deep Archive has been completed. **(call)**
- License: Apache-2.0. The README states that the project is not affiliated with rustic.
- The repository starts with fresh git history and contains no account IDs, email addresses, host names or personal paths. An automated secret and account-ID scan runs in CI. **(call)**

## Testing Decisions

Good tests here check what a user or AWS would observe, not internal structure.

- **Primary seam: the HTTP API of the running service.** Tests start the real service and use its API with the real `rustic` binary against a hot and cold repository in local folders. This covers plans, scheduling, overlap rules, snapshots, retention, restores and crash recovery.
- The service's outside dependencies are replaced only at their network or process edge: a stand-in AWS endpoint, a stand-in Docker endpoint, a webhook receiver and a controllable clock.
- **Time in rustic.** The controllable clock doesn't affect rustic, which uses system time. Retention tests create snapshots with past dates, and tests can shorten the 30-day prune age.
- **Grouping test.** Edit a plan's folders, then check that retention still treats its snapshots as one history and the next backup still finds its parent.
- **Disabled plan test.** Run maintenance with a disabled plan and check that all its snapshots remain.
- **rustic output contract.** The same suite runs against the pinned rustic version, so an upgrade that changes output fails in CI.
- **S3 tests.** Every change also runs backup, maintenance and restore against an S3-compatible test server with the real key policies. This covers upload checksums, storage class and refused reads. Anything the chosen server can't enforce is listed and covered by the stand-in AWS endpoint, policy simulation or the real AWS run instead. A small run on real AWS precedes every release. Its test objects stay locked for 90 to 180 days, at very low cost.
- **Failure tests.** A scripted stand-in for rustic covers a clean exit without a snapshot, warnings, a crash, running out of memory, cut-off output and a hang. None may be reported as healthy.
- **Config folder tests.** Fill the config folder and make database writes fail before a run, during one and while containers are stopped. Check that no run starts unrecorded, containers restart, and the alert is still sent.
- **File drop tests.** Remove part of a source and check for the warning, that retention stops, that a second backup with the same files missing doesn't clear it, and that changing folders or exclusions doesn't trigger it.
- **Maintenance tests.** Overwrite files in both buckets and check that maintenance fails before retention, that an identical repeated upload passes, and that the check passes after a rollback. Interrupt an upload, age its packs past 30 days, and check that pruning is skipped and the next backup reuses those in a saved index.
- **Health and alert table.** One table-driven test lists every unhealthy condition with its expected status and alert. It covers every alert event, missing and empty sources, a large drop in files, a missed-backup alarm that is off or unconfirmed, and failed alert delivery.
- **Container tests.** Against the stand-in Docker endpoint, cover stop and restart order, shared networks, containers that were already stopped, the time limit, a failed backup, a failed restart, a normal shutdown mid-backup, and Docker becoming unavailable mid-run. One test runs against real Docker.
- **Restore correctness.** Every restore test compares the result with a fixed set of awkward files: contents, owner, permissions, dates, links, sparse files and unusual names. A full disk and a pack that becomes unreadable midway are also tested.
- **Thaw tests.** Check that several restores thaw together and download one at a time, that a slow download or a long queue extends the window, and that an abandoned restore sends a reminder, then fails and releases maintenance.
- **Recovery without Rusticle.** Every change generates a recovery kit and follows its own commands with plain rustic and the thaw script against the stand-in AWS endpoint, then compares the restored files.
- **Attack drill.** Delete and overwrite everything with the backup key, run the rollback script, then restore and compare. Check that the script permanently deletes only the versions its preview listed. It runs against the test server in CI, and in a separate AWS test account before 1.0 and after any security change.
- **Schedule tests.** Cover clock changes, time zones, catching up and retries.
- **Upgrade tests.** Migrate from every released database version. Keep a sample settings copy, settings block and recovery kit from every released format, and recover from each.
- **Browser tests.** Cover first setup, running a backup, and restoring with a key.
- **Crash tests.** Kill the service mid-backup, mid-thaw, mid-download and while containers are stopped, then check recovery. After a restart mid-thaw, check that progress continues without the key, that only missing packs are requested, and that the key is asked for when needed.
- **Storage class tests.** With plans in different classes, check that runs queue across the install, that a moved subfolder stays in the first plan until the new plan's first successful backup and is in exactly one plan afterwards, that changing class keeps old snapshots restorable and outside retention, that a restore blocks maintenance only for its own class and only once thawing starts, and that an estimate is redone if maintenance ran after it.
- **Recovery tests.** Recover after losing everything, after losing only the config folder, and while the old install still runs. Check that plans return paused with their snapshots and protection marks, that retention removes nothing before a plan is resumed, that a half-restored folder triggers the warning, and that the old install stops itself. Also cover a missing, damaged, forged and too-new settings copy, replacing an invalid one, failed saves, a takeover between an old install's check and its save, a copied config folder running on two installs, an older config folder restored on one, a crash between recording a save's ID and sending it, and every combination of settings copy and repository that setup can find.
- **Memory test.** Measure idle memory, run many backups, listings and restores, and measure again. Fail above the target or if memory keeps climbing across cycles. A short version runs on each change and a long version before each release. The long version also measures rustic's peak memory at several chunk counts, alone and with a backup, restore and listing together, and fails above the documented limits. Small chunks stand in for terabytes of data.
- **Secrets test.** Run every flow with known secret values and check that none appear in logs, API responses or process arguments, and that none are readable in the database file.
- **Terraform tests.** Validate and plan for each storage class. After applying to a test account, simulate the identity policies to prove what the backup and restore keys can't do. The predecessor's policy test script is prior art.
- **Manual acceptance on real AWS before 1.0.** Stand-ins can't reproduce Object Lock, archive behaviour or thaw timing. Cover one restore from each storage class, one restore of more than 1,000 packs, a restart mid-thaw, each alert, recovery of plans, settings and files on a clean machine using only the recovery kit and AWS admin access, restoring the files with plain rustic and the thaw script but without Rusticle, and connecting an existing repository.

## Out of Scope

- Visual design, which is in [docs/design](../design/README.md), and the choice of UI framework.
- Storage other than AWS Glacier classes created by this project's Terraform, including S3 Standard.
- Choosing a storage class by file size, pattern or single file within a plan.
- More than one repository per storage class.
- For later versions: searching across snapshots, scheduled restore tests, and multiple users or single sign-on.
- Restoring over live data.
- Undoing a settings change on a healthy install, or browsing older settings copies in the UI.
- Recovering webhook addresses, the admin password, run history or size history.
- Running two active installs on the same repositories.
- Moving stored data between storage classes or regions, and replication. Changing a plan's class uploads the data again.
- Repacking partly used archived data.
- Running Terraform or holding AWS admin access inside the container.
- Built-in HTTPS.
- Ready-made webhook formats for services such as ntfy and Discord.
- Managing several NAS devices from one UI.

## Further Notes

### Build order

Version 1 keeps its full scope and is built in five milestones. The data model allows several storage classes from the start.

1. The risk checks below, and Terraform with the thaw and rollback scripts.
2. New setup, several plans in one storage class, backup, alerts, the settings copy and the Unraid template.
3. Maintenance, protecting and deleting snapshots, restore of whole snapshots with bundled prices, recovery, connecting an existing repository, and stopping containers.
4. Several storage classes, moving a subfolder and changing class.
5. Browsing, the size breakdown, restoring selected files, comparison, storage and cost.

Setup choices stay hidden until they are built.

### To verify early

These could change the design, so they come first in the build:

1. rustic's dry run lists the full set of packs for whole-snapshot and selected-file restores using only the backup key. This worked with rustic 0.12.0 on local folders with the cold packs unreadable; it still needs checking on S3.
2. An interrupted rustic restore can be continued in the same folder.
3. Object listings made with the backup key report thaw status for both archive classes, including after a window is extended.
4. Connecting a repository last written by rustic 0.11 does not cause a significant re-upload. The 0.12 release notes say file splitting changed in rare cases. If the re-upload turns out to be significant, return to the owner before building support for existing repositories, with the measured size and cost. **(call)**
5. Idle memory is within target with the chosen libraries.
6. rustic's S3 `throttle` option limits upload speed reliably. It does with rustic 0.12.0 on the S3 test server, as long as the repository has a pack size limit.
7. An interrupted S3 upload resumes without sending again any data in a saved index, including after maintenance. rustic 0.12.0 saves an index every 5 minutes or 50,000 chunks, so newer data is sent again.
8. Which S3 test server enforces Object Lock, versioning, archive storage classes and the key policies, and where its gaps are.
9. rustic 0.12 accepts a past time for a backup, and groups both parents and retention by label alone.
10. How rustic's peak memory grows with the number of chunks, up to at least 10 million, alone and with a backup, restore and listing together. Measured with rustic 0.12.0 on local folders: linear with chunks, and 10 million small chunks needed a 4 GB limit for all three together.
11. rustic reports the unused data left in partly used packs in a form Rusticle can read.

### Left to the builder

Go libraries, API shape, database schema, log format, live update method, cache size limits, grace periods, the threshold for a large drop in files, rate limits, and internal code structure.

### Platforms

Unraid is tested and documented fully, including a Community Apps template. Other NAS systems that run Docker Compose are best effort.
