# rustic behavior the design depends on

Checked on 2026-12-20 with **rustic 0.12.0**, the version pinned in [scripts/fetch-rustic.sh](../../scripts/fetch-rustic.sh), on macOS (arm64) and Linux (arm64, Ubuntu 24.04). The amd64 builds were not run. Repositories to upgrade were made with rustic 0.11.4. Both downloads were checked against published checksums.

Run every check again with:

```sh
scripts/check-rustic.sh               # everything, 1 to 4 minutes
scripts/check-rustic.sh pack_lists    # one section
```

It uses made-up data in a temporary folder, never contacts AWS, and fails if a result below changes. Section names appear in brackets. Each finding says whether it was **observed**, read in the **source** of rustic 0.12.0 (`rustic_core` 0.14.0), or **inferred**.

## Answers

| Question | Answer |
|---|---|
| Does a dry run list every pack a restore needs, with cold packs unreadable? | Yes, exactly, for whole snapshots, selected files and a folder |
| Can an interrupted restore continue in the same folder? | Yes, and the result is correct. Only the missing packs are read |
| Does upgrading from 0.11 upload much again? | No. Nothing for unchanged files, and about 0.02% of data that is read again |
| Can backups have a past time, and are parents and retention grouped by label alone? | Yes, with `--group-by label` on both commands, also after folders change |
| Is unused data in partly used packs readable? | Only from debug text. It is not in any JSON output |
| Does a 30-day pack age keep an interrupted upload's progress? | Yes, for packs already in a saved index. Up to about 5 minutes of newer packs are lost with or without it |
| Does each backup write one object under `snapshots/`? | Yes: one in the hot bucket and one in the cold |
| Does rustic use lock files? | No. Rusticle alone must keep backups and prunes apart |

## Contradictions with the spec

The spec and decision records are unchanged. These need a decision or a correction in [the design](../specs/2026-12-19-rusticle-design.md).

1. **An interrupted upload does send some finished data again.** It affects "To verify early" item 7, "Maintenance" (pruning) and "Testing Decisions" (maintenance tests). A run stopped before its first index is saved keeps nothing.
2. **"Pruning ignores data packs less than 30 days old" is not true of packs missing from the index.** They are deleted whatever their age. It affects "Maintenance". This costs no progress, because rustic can't reuse those packs.
3. **A stopped restore also exits with 0.** The spec and [ADR 0001](../adr/0001-run-rustic-as-a-separate-program.md) say this only about backups. "Restores" has no rule for when a download counts as finished.

Two more results contradict nothing, but the design doesn't cover them:

- **0.12 reads a file again when its inode number changes, and 0.11 did not.** It affects "Backups". See [Upgrading](#upgrading-from-011-upgrade).
- **A dry run creates the restore folder**, so an estimate leaves an empty folder behind unless it is given a temporary one. It affects "Restores".

## Pack lists for restores [pack_lists]

```sh
rustic --dry-run --dry-run-warmup --warm-up-batch 100 --warm-up-command "/path/to/record list.txt %ids" \
  restore <snapshot> <folder>
```

`record` appends its arguments to a file. Every file in the cold folder was unreadable during the dry run.

- **Observed:** for a whole snapshot, the list was identical to the set of data packs that snapshot had written: 10 of the 13 in the repository. The rest belonged to a later snapshot.
- **Observed:** for three files chosen with `--glob` it listed 6 packs, and for one folder (`<snapshot>:/source/b`) 5. In all three cases, the restore succeeded with only the listed packs readable, and all SHA-256 hashes matched. The two smaller restores failed when any one listed pack was unreadable. The lists are therefore complete, with nothing needless.
- **Observed:** a restore that meets an unreadable pack crashes with a non-zero exit code (134 on macOS) and doesn't print `restore done`.
- **Source:** with a batch size above 1, `%ids` passes many IDs to one command. The default is one command per pack.

**Not settled here:** file permissions stand in for Glacier. Like archived objects, the packs are listed with their size but can't be read. Unlike S3, the refusal is immediate, isn't retried, and has no `InvalidObjectState` error. Thaw times, expiry and the backup key's real policy are not simulated, so item 1 still needs a check on S3.

## Continuing an interrupted restore [interrupted_restore]

One pack was replaced by a named pipe, which holds the restore partway for as long as needed. It was then stopped with SIGTERM and, in a second run, SIGKILL.

- **Observed:** it stopped partway. 13 of 14 files were correct, and 1 of 12 packs was still needed. On Linux, SIGKILL left 11 files correct and 6 of 13 packs needed.
- **Observed:** a dry run on the same folder listed only the packs still needed. With only those readable, running the same restore again succeeded. Hashes, permissions and dates all matched the source.
- **Observed:** SIGTERM gives exit code 0. Only a finished restore prints `restore done`.
- **Observed:** an unfinished file can already have its final size, so size can't show which files are complete.
- **Source:** dates are set after all contents are written. When continuing, a file with the right size and date is trusted without reading it, and every other file is compared chunk by chunk. `--verify-existing` compares them all.
- **Inferred:** after a thaw expires, only the packs still needed have to be thawed again.

## Upgrading from 0.11 [upgrade]

**The re-upload is not significant.** A file is split again only when it is read again, which a normal first backup after the upgrade doesn't do.

| Data, backed up by 0.11.4 and then 0.12.0 | First backup, nothing changed | Everything read again (`--force`) |
|---|---|---|
| 1,000 files of 100 KB, 7 runs | 0 | 0 |
| Large files, 15 runs of 2 GiB | 0 | 7.1 MB of 32.2 GB (0.022%) |
| Like a disk image, 15 runs of 236 MB | 0 | 1.6 MB of 3.5 GB (0.044%) |
| Split 16 times smaller, 15 runs of 1 GiB | 0 | 45.3 MB of 16.1 GB (0.28%) |

- **Observed:** the unchanged first backup added about 550 bytes to the cold folder, the snapshot itself. A second full read uploaded nothing. 0.11.4 reading everything again uploaded nothing, so the version makes the difference.
- **Source:** 0.11 left one byte out of the 64-byte window it uses to choose where to split, just after each chunk's minimum size. A split there can move, and later ones soon line up again. Files under 512 KiB are never split. The code that splits files behaves the same in 0.11.0, 0.11.3 and 0.11.4.
- **Inferred:** moved splits are rare enough to make the 2 GiB runs noisy: 13 of 15 uploaded nothing. Chunks 16 times smaller should make the uploaded share 16 times larger. 0.28% / 16 is 0.018%, close to the 0.022% measured directly.

**Estimated cost**, if everything is read again:

| Repository | Uploaded again | Instant Retrieval | Flexible Retrieval | Deep Archive |
|---|---|---|---|---|
| 1 TB | 0.2 GB | $0.0008 a month | $0.0007 a month | $0.0002 a month |
| 10 TB | 2 GB | $0.008 a month | $0.0072 a month | $0.002 a month |

Requests add less than a cent: about 60 packs of 32 MiB at no more than $0.05 per 1,000. Even at the disk image's 0.044%, 10 TB costs under $0.02 a month. Prices are for N. Virginia, per GB a month: $0.004, $0.0036 and $0.00099, from the AWS price lists for [S3](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonS3/current/us-east-1/index.json) (published 2026-12-14) and [Deep Archive](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonS3GlacierDeepArchive/current/us-east-1/index.json) (published 2026-12-10), read on 2026-12-20.

**Inode numbers.** 0.12 also compares inode numbers to decide whether a file changed.

- **Observed:** after copying 1,000 files so that only their inode and change time differed, with change times ignored, 0.11.4 read none again and 0.12.0 read all 1,000. With `--ignore-inode`, 0.12.0 read none.
- **Inferred:** where inode numbers change between runs, as some network and merged file systems do, every backup would read the whole source. That costs hours of disk reading, not uploads. Unraid's user shares were not tested.
- **Source:** with `--ignore-inode`, rustic still compares size, modification time and change time, which is what 0.11 did.

## Past times and grouping [grouping]

```sh
rustic backup --group-by label --label <plan> --host <host> --time '2026-01-02 03:00:00' <folders>
rustic forget --group-by label --filter-label <plan> --keep-daily 2 --json
```

- **Observed:** the snapshot carries the past time, and retention uses it.
- **Observed:** after adding a folder, then removing one and changing the host, each backup still used the plan's last snapshot as parent and read no unchanged file again. Another plan's newer snapshot was not used.
- **Observed:** retention treated the whole plan as one group. Without a filter, each label was its own group.
- **Observed:** without `--group-by label`, the changed plan had no parent and retention split it into 4 groups. Both commands need the option.
- **Observed:** each of 6 backups wrote one object under `snapshots/` in the hot folder and one in the cold, including a backup of unchanged files.

## Pruning and unused data [unused_data, options]

- **Observed:** `--repack-cacheable-only` still defaults to true for hot/cold repositories. With every cold pack unreadable, `prune --max-unused 0B --max-repack unlimited` succeeded. With `--repack-cacheable-only=false` it failed. `--max-unused` therefore has no effect on data packs here.
- **Observed:** the first prune only marks unused packs. A later one deletes them, once they have been marked for longer than `--keep-marked`.
- **Observed:** `--keep-delete` is refused. The option is now `--keep-marked`, with a default of 23 hours. `--keep-pack` defaults to 0 days.
- **Observed:** there is no `[prune]` section in the configuration, and a profile that has one is refused. Prune settings must be command options.
- **Observed:** `repoinfo --json` gives the number and size of objects and of data in the index, but nothing about unused data. Its sizes include unused data.
- **Observed:** the exact unused bytes are in the statistics that prune prints at debug level:

  ```sh
  rustic --dry-run --log-level-dryrun debug prune
  ```

  Add up `unused_size` for each `blob_type: Data` entry whose status has both `HasUsedBlobs` and `HasUnusedBlobs`. One run gave 4,200,658 bytes, exactly the stored size minus the size of the same files in a new repository.
- **Observed:** the normal line `unused size after prune: 4.0 MiB (48.27% of remaining size)` is easier to read, but rounded.
- **Source:** that line also counts unused packs kept only because they are younger than `--keep-pack`, so it is too high for "unused data in partly used packs". The debug text is Rust's internal format and may change in any release.

## Interrupted uploads and pruning [interrupted_upload]

rustic only reuses packs that are in a saved index. **Source:** during a backup it saves one when a pack is finished and either 5 minutes or 50,000 chunks have passed since the last.

- **Observed, stopped before the first index:** SIGTERM after 11 packs (64 MB of 1.5 GB) gave exit code 0, no snapshot and no index. The next backup uploaded all 1.5 GB again.
- **Observed, stopped after an index:** SIGKILL left 128 packs (606 MB of 1.5 GB), of which 602 MB were indexed. Copies of that repository were then treated differently:

  | Before the next backup | Uploaded again |
  |---|---|
  | No prune | 898 MB, exactly what was not indexed |
  | Two prunes with `--keep-pack 30d` | 898 MB, the same |
  | Two prunes without it | 1,500 MB, everything |

  A restore after the second case matched the source.
- **Observed:** packs missing from the index were deleted by two prunes despite `--keep-pack 30d`. **Source:** prune leaves them alone if it has no index file to rewrite.
- **Inferred:** once packs are older than 30 days, `--keep-pack 30d` protects them no more than leaving it out does. Skipping prune after an unfinished upload, as the spec requires, is therefore needed.
- **Inferred:** an upload that is always interrupted within its first 5 minutes never makes progress.

**Locks.**

- **Observed:** while a backup was paused partway, the repository held only `config`, `data`, `index`, `keys` and `snapshots`. Two prunes ran beside it without waiting or warning, and deleted packs.
- **Inferred:** a running backup's newest packs are also missing from the index, so prunes could delete packs it still needs. `--keep-marked` gives 23 hours of protection. Rusticle must prevent the overlap, and nothing stops someone running plain rustic at the same time.

**Not settled here:** local folders stand in for S3. Upload retries, unfinished multipart uploads and slow connections were not tested.
