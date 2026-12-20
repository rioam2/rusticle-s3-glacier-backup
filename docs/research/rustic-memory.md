# rustic memory

Measured on 2026-12-20 and 2026-12-21 with **rustic 0.12.0**, the version pinned in [scripts/fetch-rustic.sh](../../scripts/fetch-rustic.sh). This answers "To verify early" item 10 in [the design](../specs/2026-12-19-rusticle-design.md) and ticket 5.

**The measured system** is one Apple M1 Pro Mac (10 cores, 16 GB, macOS 26.4.1) running Docker Desktop (engine 29.9.3). Every measurement here ran on it, either directly ("macOS") or in a container.

Run it again with:

```sh
scripts/measure-rustic-memory.sh                  # everything: many hours, about 15 GB of free disk
SCALE=1000 scripts/measure-rustic-memory.sh       # a quick check that the script works, a few minutes
LIMITS=4g scripts/measure-rustic-memory.sh c3     # one cell, with its own container limit
```

It uses made-up data in a temporary folder, never contacts AWS, and prints one row per process. Each finding says whether it was **observed** or **inferred**. Nothing here was read from rustic's source. Numbers marked **extrapolated** were not measured.

## Answer

**Recommendation:** the 2 GB container limit holds only for small repositories. Keep it as the Compose default and document the limit for each size. GB here are Docker's (1 GB = 1,024 MB):

| Repository, at 1 MiB average chunks | Chunks | Limit for a backup, a restore and a read-only process together | Basis |
|---|---|---|---|
| Up to about 1 TB | 1 million | **2 GB** | Measured in pieces, **extrapolated** as a whole |
| About 3 TB | 3 million | **3 GB** | **Extrapolated** |
| About 10 TB | 10 million | **6 GB** | **Extrapolated** |

- **Observed:** with 10 million small chunks, a backup alone was killed at 2 GB, both times. At 3 GB, all three together lost a process. At 4 GB, all three together ran, with 3.9 GB in use (two runs, 3,891 and 3,938 MB).
- **Observed:** with normal chunks, a restore of a file of 1 to 4 GiB needed about 1.3 GB, and the three together about 1.3 GB (2 GiB file, 2 GB limit, no kill).
- **Observed:** nothing else grows much: not snapshots (up to 3,000), not files (up to a million), not the number of CPUs.
- The limits above add the two parts and a margin. See [Recommended limits](#recommended-limits).
- If the limit is too low, Linux kills a rustic process with SIGKILL. See [Too little memory](#too-little-memory). Which process dies is not predictable.

## Setup

| | |
|---|---|
| rustic | 0.12.0, official release builds (darwin arm64 and linux arm64), checked against the pinned checksums |
| Container | In the measured system's Docker VM: Linux 7.0.14 (cgroup v2), 10 CPUs, 8 GB for all containers, `alpine:3.23`, arm64 |
| Container limit | `docker run -m <limit> --memory-swap <limit>`: no swap. A run starts with an empty page cache. Default: no CPU limit |
| Repository | A local folder, not S3. `RUSTIC_NO_CACHE=true`, password from the environment, no profile |
| Small chunks | `--set-chunk-size 128B --set-chunk-min-size 64B --set-chunk-max-size 1KiB`: 190 bytes on average, so 10 million chunks are 2 GB of data |
| Normal chunks | rustic's defaults. On random data the average was 1.5 to 1.65 MiB (4 runs, 42 to 2,795 chunks) |
| Other rustic settings | Defaults. One backup is `backup --as-path /source <folder>`; one restore is `restore latest:/source <folder>`; one listing is `ls --recursive latest:/source`; an estimate is `restore --dry-run` |

Memory is **the peak resident set size of each process**, as `/usr/bin/time` reports it (`-l` on macOS, `-v` in the container). It is in MB (1 MB = 1,048,576 bytes). In the container, the script also samples the container's cgroup every 0.1 seconds:

- **Container, without cache:** the highest `anon` figure sampled in `memory.stat`. This is memory the processes hold and Linux cannot drop. Use it to judge a limit.
- **Container peak with cache:** `memory.peak`, which includes the page cache from reading and writing the repository. Linux drops cache when memory is short, so a peak at the limit is not a problem by itself.

The sum of the process peaks is higher than the container's use, because processes peak at different times.

## Cells

| Cell | Files | Chunks in the repository | What it varies |
|---|---|---|---|
| c1, c2, c3 | 100 | 0.995, 2.99 and 10.05 million (c3 also once 9.95 million, before the script asked for a little more) | Chunks |
| f1, f2, f3 | 10 thousand, 100 thousand, 1 million | about 1 million | Files |
| x1 | 1 million small and 100 big | 9.95 million | Both: a million files and about 10 million chunks |
| s | 100 | 100 thousand, with 10, 100, 1,000 and 3,000 snapshots | Snapshots |
| k1, k2 | 1 | 42 to 2,795, normal then small | Chunk size, same chunk count |

A small file is one chunk. A big file holds many. In x1's runs of all three together, the restore reads only the 100 big files, because the whole snapshot and the source would not both fit on the disk. The listing reads everything.

Every cell ends with checks that the files, chunks and snapshots are as many as asked, that restores restored every file and printed `restore done`, and that listings were complete.

**Backup, restore and listing together** is one `backup` of changed files, one `restore` of the whole snapshot and one read-only process (`ls` or `restore --dry-run`), started at the same moment. The tables call it `together-ls` and `together-estimate`. Alone means one process.

## What makes memory grow

**Chunks. Observed, in the container.** Memory grows in a straight line with the number of chunks that the files refer to, when each file refers to many:

| Chunks | `ls` | `restore` | `backup` |
|---|---|---|---|
| 0.995 million | 187 MB | 193 MB | 236 MB |
| 2.99 million | 540 MB | 541 MB | 687 MB |
| 10.05 million | 1,771 to 1,790 MB | 1,770 to 1,790 MB | 2,256 to 2,280 MB (3 and 4 GB limits) |
| Growth per chunk (calculated) | 176 bytes | 176 bytes | 225 bytes |

The same line runs from 1 to 3 million and from 3 to 10 million. A backup was killed at 2 GB with 10 million chunks.

**Files. Observed, in the container.** A million files with one chunk each cost nothing for a backup or a listing (both at the 134 MB that any rustic process needs). They add to a restore and an estimate: 171, 194 and 320 MB (restore) at 10 thousand, 100 thousand and 1 million files, about 140 bytes a file above 100 thousand. For comparison, 100 files with a million chunks restored in 193 MB, against 337 MB for a million files with a million chunks. On macOS there was no clear trend with files.

- **Inferred:** the growth per chunk comes from the list of chunk IDs in each file's entry, which rustic loads when it reads the snapshot. The index of a million chunks fits under the 134 MB every process needs. In the file cells, a million chunks in the index didn't raise a backup above that floor. The IDs are about 176 bytes each in a process, which is more than their 32 bytes.

**Snapshots. Observed.** No effect. With 3,000 snapshots, listing took 155 MB on macOS (142 MB with 10 to 100) and 134 MB in the container at every count. A backup took 187 MB with 10 and 183 MB with 3,000 on macOS.

**Together. Observed.** The container's use is below the sum of the processes. At 10 million chunks it was 3,891 and 3,938 MB, where the sum of the three peaks was 5,800 and 5,858 MB. At 1 million chunks it was 385 to 417 MB, which is three times the 128 MB floor.

**Data size and chunk size. Observed, in the container.** With normal chunks, a restore takes memory in proportion to the data until about 1 GiB, then stays at about 1.3 GB, while with small chunks and the same chunk count it takes 128 MB:

| File | Chunks | Restore, container (MB) | All three together, container (MB) |
|---|---|---|---|
| 64 MiB | 42 | 142 | 385 |
| 256 MiB | 165 | 555 | 494 |
| 1,024 MiB | 650 | 1,309 | 1,271 |
| 2,048 MiB | 1,339 to 1,382 | 1,298 to 1,330 | 1,282 to 1,291 |
| 4,096 MiB | 2,795 | 1,316 | 1,325 |
| 2,048 MiB with small chunks | the same | 128 | 385 |

- **Inferred:** a restore holds a fixed amount of pack data in memory, up to about 1.3 GB, so it depends on the bytes read, not the number of chunks. The cause was not found.
- **Observed:** two threads instead of ten (`--cpus 2` and `RAYON_NUM_THREADS=2`) changed nothing at 3 million chunks: 1,762 to 1,771 MB for the three together and 539 to 543 MB for a restore, in the same range as the default. With normal chunks, one restore with `RAYON_NUM_THREADS=2` used 1,328 MB, against 1,298 to 1,330 MB by default.
- **Observed:** a backup with normal chunks and 512 MiB of new data peaked at 233 to 252 MB in the container (218 to 240 MB in use). With 16 and 64 MiB of new data it stayed at the 134 MB floor. The first backup into a new repository peaked at 293 MB (64 MiB) to 395 MB (4 GiB) on macOS. Larger amounts of new data were not tested.

**macOS and Linux differ. Observed.** The same work takes more on macOS: a backup in the f3 cell took 346 to 370 MB there and 134 MB in the container. The container is what the limit applies to.

## Too little memory

**Observed.** The container keeps running. Linux kills rustic processes with SIGKILL, and the runner records their code as 9 (the signal number), or none if the shell around the process was killed too.

| Limit | Cell | What ran | Result |
|---|---|---|---|
| 384 MB | c1 (1 million chunks) | All three | 1 kill: the backup (code 9). The three need about 385 MB |
| 512 MB, 640 MB | c1 | All three | No kill (385 MB in use) |
| 2 GB | c3 (10 million chunks) | Backup alone | Killed (code 9) in both runs, at 2,033 and 2,042 MB |
| 2 GB | c3 | All three | 3 kills in two runs. The backup, restore and listing all ended abnormally (code 9 each, and once a backup with no code) |
| 2 GB | c3 | `ls`, `estimate`, restore, alone | No kill (1,731 to 1,754 MB) |
| 3 GB | c3 | All three | 1 kill: the **listing**, while the backup held more |
| 4 GB | c3 | All three | No kill, two runs (3,891 and 3,938 MB in use) |

- **Observed:** a listing was killed when the backup was larger, so Linux doesn't always stop the biggest process.
- **Inferred:** a Go program that starts rustic sees a process ended by a signal (no exit code). Rusticle should treat a SIGKILL as probably out of memory, and say so in the run. The kill is not certain to be out of memory.
- **Not tested:** the Rusticle service in the same container. The spec says "rustic is stopped before the service". The Linux OOM killer chooses by memory and a per-process score, and that wasn't checked with the service.
- **Observed:** page cache didn't cause kills. In 2 GB runs of c2 (three runs), f3 and k1, the peak with cache was 2,048 MB while 128 to 1,291 MB were in use, and nothing was killed.

## Recommended limits

How the limits were chosen:

1. Take the memory in use in the container for all three together, for that number of chunks. It was measured with small chunks.
2. Add about 900 MB for normal chunk sizes. **Extrapolated.** It is the difference between normal and small chunks at 2 GiB with the same chunk count: 1,282 to 1,291 against 385 MB.
3. Multiply by 1.25 and add 50 MB for the Rusticle service (the idle target in the spec). Round up to a whole GB (1 GB = 1,024 MB).

| Chunks (1 MiB average) | Together, small chunks | Together, normal-chunk part | With margin and service | Limit |
|---|---|---|---|---|
| 1 million | 385 to 417 MB (c1, f1, f2, f3) | + about 900 MB | 1.66 GB | **2 GB** |
| 3 million | 1,034 to 1,258 MB (c2) | + about 900 MB | 2.68 GB | **3 GB** |
| 10 million | 3,891 to 3,938 MB (c3, 4 GB limit) | + about 900 MB | 5.95 GB | **6 GB** |

- Smaller repositories need less than 2 GB only if their files are small. A repository whose files are 1 GiB or more needs 1.3 GB for a restore at any size, so keep 2 GB. With 2 GiB files, a restore took 1.3 GB alone, and all three took 1.3 GB (2 GB limit, no kill, 3 runs).
- If Rusticle ran one process at a time, 10 million chunks would need about 2.3 GB for a backup (2.2 GB measured with small chunks, plus about 100 MB) and about 2.9 GB for a restore (1.75 GB measured, plus about 1.2 GB). Both are **extrapolated**. The spec lets the read-only process wait if there is no room for it beside a backup and a restore, so a limit between these and the table's is workable at the cost of waiting.
- 10 million chunks are 10 TiB at 1 MiB, but the average chunk on random data was 1.5 to 1.65 MiB, which would make it 15 to 16 TiB. The table uses the spec's 1 MiB, which gives more chunks and is the safer side.
- No test limit went above 4 GB, because Docker had 8 GB on the measured system. The 6 GB figure is built from two measured parts, not measured.

## How the small chunks map to real sizes

- Memory that grows with chunks follows the number of chunks, not the bytes. So 10 million small chunks (2 GB of data) stand for 10 million normal chunks (10 TiB at 1 MiB average). **Inferred** from the k cells: a listing of a file with normal chunks and one with the same number of small chunks both took 134 MB.
- Memory that grows with the bytes read (the 1.3 GB in a restore, about 100 MB in a backup) does not show up with small chunks, so the k cells measure it separately with normal chunks.
- The two parts were never measured in one run, because 10 million normal chunks are 10 TiB. Their sum is **extrapolated**, and assumes the two don't overlap. If they overlap, the real need is lower.

## Not tested

- Real S3 or Glacier: the repository is a local folder. Network buffers and retries are not included.
- amd64 and Unraid. The Linux binary is arm64, and the kernel is Docker Desktop's.
- The Rusticle service in the same container, and which process the OOM killer picks then.
- Limits above 4 GB, and 10 million normal-size chunks.
- A cell of 10 million chunks in 100 thousand files (f4 in the script). x1 covers a million files and 9.95 million chunks, at a 4 GB limit, once.
- Idle memory of the service. That belongs to the service test.
- Warm-up (Glacier restores): the runs didn't use `--warm-up`.
- Many cells ran once. The "Runs" column shows how many times. Where there are several, the table gives the range.

## Raw results

One row per measurement. The c3 rows combine runs at 9.95 and 10.05 million chunks. For the k cells, the backups of 1,024 and 4,096 MiB had no new data and are left out. "Cell" is explained under [Cells](#cells). Memory is in MB. "Each process" shows the peak of each process when several ran together.

### On the measured system, directly (macOS, no limit)

| Cell | Scenario | Runs | Sum of process peaks (MB) | Each process (MB) | Peak footprint, sum (MB) |
|---|---|---|---|---|---|
| c1 | backup | 1 | 688 |  | 680 |
| c1 | snapshots | 1 | 141 |  | 133 |
| c1 | ls | 1 | 519 |  | 511 |
| c1 | estimate | 1 | 627 |  | 619 |
| c1 | together-ls | 1 | 1750 | backup 574; restore 650; ls 527 | 1727 |
| c1 | together-estimate | 1 | 1700 | backup 566; restore 552; estimate 582 | 1677 |
| c1 | restore | 1 | 616 |  | 621 |
| c2 | backup | 1 | 949 |  | 840 |
| c2 | snapshots | 1 | 141 |  | 133 |
| c2 | ls | 1 | 817 |  | 810 |
| c2 | estimate | 1 | 924 |  | 917 |
| c2 | together-ls | 1 | 2566 | backup 1011; restore 878; ls 677 | 2387 |
| c2 | together-estimate | 1 | 2385 | backup 886; restore 789; estimate 710 | 2517 |
| c2 | restore | 1 | 1053 |  | 1112 |
| c3 | backup | 3 | 2432–2774 |  | 2537–2768 |
| c3 | snapshots | 3 | 141 |  | 133–134 |
| c3 | ls | 3 | 1933–2400 |  | 2183–2394 |
| c3 | estimate | 3 | 1881–2881 |  | 2248–2875 |
| c3 | together-ls | 3 | 5770–7848 | backup 2663–2722; restore 2005–3439; ls 956–1687 | 6545–7282 |
| c3 | restore | 3 | 1636–2098 |  | 1773–2560 |
| f1 | backup | 1 | 421 |  | 428 |
| f1 | snapshots | 1 | 141 |  | 133 |
| f1 | ls | 1 | 382 |  | 375 |
| f1 | estimate | 1 | 497 |  | 490 |
| f1 | together-ls | 1 | 1016 | backup 338; restore 365; ls 313 | 1221 |
| f1 | together-estimate | 1 | 1109 | backup 355; restore 377; estimate 377 | 1179 |
| f1 | restore | 1 | 502 |  | 496 |
| f2 | backup | 1 | 366 |  | 358 |
| f2 | snapshots | 1 | 141 |  | 134 |
| f2 | ls | 1 | 376 |  | 369 |
| f2 | estimate | 1 | 511 |  | 503 |
| f2 | together-ls | 1 | 1078 | backup 342; restore 372; ls 364 | 1103 |
| f2 | together-estimate | 1 | 1060 | backup 355; restore 337; estimate 368 | 1219 |
| f2 | restore | 1 | 513 |  | 505 |
| f3 | backup | 4 | 346–370 |  | 338–363 |
| f3 | snapshots | 4 | 141 |  | 133 |
| f3 | ls | 4 | 355–395 |  | 348–387 |
| f3 | estimate | 4 | 406–555 |  | 398–548 |
| f3 | together-ls | 4 | 938–1228 | backup 301–344; restore 325–536; ls 312–375 | 985–1205 |
| f3 | together-estimate | 2 | 1000–1430 | backup 310–337; restore 348–542; estimate 343–551 | 1002–1407 |
| f3 | restore | 1 | 363 |  | 365 |
| x1 | backup | 1 | 2382 |  | 2337 |
| x1 | snapshots | 1 | 141 |  | 133 |
| x1 | ls | 1 | 1160 |  | 1880 |
| x1 | estimate | 1 | 1741 |  | 1933 |
| x1 | together-ls | 1 | 5565 | backup 2499; restore 2000; ls 1066 | 6546 |
| x1 | restore | 1 | 2162 |  | 2442 |
| s | snapshots-10 | 1 | 142 |  | 134 |
| s | backup-10 | 1 | 187 |  | 179 |
| s | snapshots-100 | 1 | 142 |  | 135 |
| s | backup-100 | 1 | 180 |  | 172 |
| s | snapshots-1000 | 1 | 146 |  | 138 |
| s | backup-1000 | 1 | 180 |  | 172 |
| s | snapshots-3000 | 1 | 155 |  | 147 |
| s | backup-3000 | 1 | 183 |  | 175 |

### In a Linux container on the measured system, with a memory limit

| Cell | Limit | Scenario | Runs | Sum of process peaks (MB) | Each process (MB) | Container, without cache (MB) | Container peak with cache (MB) | Killed |
|---|---|---|---|---|---|---|---|---|
| c1 | 384m | together-ls | 1 | 503 | backup 132; restore 185; ls 186 | 300 | 384 | 1 kill: backup 9 |
| c1 | 512m | together-ls | 1 | 614 | backup 237; restore 191; ls 186 | 385 | 512 | no |
| c1 | 640m | together-ls | 1 | 611 | backup 236; restore 187; ls 188 | 385 | 640 | no |
| c1 | 2g | backup | 1 | 236 |  | 215 | 468 | no |
| c1 | 2g | snapshots | 1 | 134 |  | 128 | 142 | no |
| c1 | 2g | ls | 1 | 187 |  | 139 | 271 | no |
| c1 | 2g | estimate | 1 | 187 |  | 166 | 270 | no |
| c1 | 2g | together-ls | 1 | 622 | backup 237; restore 199; ls 187 | 385 | 833 | no |
| c1 | 2g | together-estimate | 1 | 618 | backup 236; restore 194; estimate 187 | 392 | 834 | no |
| c1 | 2g | restore | 1 | 193 |  | 177 | 651 | no |
| c2 | 2g | backup | 3 | 687–689 |  | 627–671 | 1369–1372 | no |
| c2 | 2g | snapshots | 1 | 134 |  | 128 | 142 | no |
| c2 | 2g | ls | 3 | 539–542 |  | 449–517 | 776–779 | no |
| c2 | 2g | estimate | 1 | 541 |  | 523 | 778 | no |
| c2 | 2g | together-ls | 3 | 1764–1771 | backup 686–689; restore 539–542; ls 539–541 | 1034–1170 | 2048 | no |
| c2 | 2g | together-estimate | 1 | 1767 | backup 688; restore 539; estimate 540 | 1258 | 2048 | no |
| c2 | 2g | restore | 3 | 539–542 |  | 519–524 | 1914 | no |
| c3 | 2g | backup | 2 | 2042 |  | 2033–2042 | 2048 | 2 kills: backup 9 |
| c3 | 2g | snapshots | 2 | 134 |  | 128 | 141 | no |
| c3 | 2g | ls | 2 | 1771 |  | 1731–1754 | 2048 | no |
| c3 | 2g | estimate | 2 | 1770–1772 |  | 1747 | 2048 | no |
| c3 | 2g | together-ls | 2 | 2529–4558 | backup 0–2038; restore 881–1659; ls 860–1648 | 2038 | 2048 | 3 kills: backup 9, backup no code saved, ls 9, restore 9 |
| c3 | 2g | restore | 2 | 1770–1771 |  | 1747–1750 | 2048 | no |
| c3 | 3g | backup | 1 | 2256 |  | 2195 | 3072 | no |
| c3 | 3g | ls | 1 | 1771 |  | 1754 | 2545 | no |
| c3 | 3g | together-ls | 1 | 5372 | backup 2258; restore 1768; ls 1346 | 3053 | 3072 | 1 kill: ls 9 |
| c3 | 3g | restore | 1 | 1773 |  | 1747 | 3072 | no |
| c3 | 4g | backup | 2 | 2259–2280 |  | 2194–2221 | 4096 | no |
| c3 | 4g | snapshots | 1 | 134 |  | 128 | 142 | no |
| c3 | 4g | ls | 2 | 1773–1790 |  | 1739–1761 | 2547–2571 | no |
| c3 | 4g | estimate | 1 | 1790 |  | 1764 | 2572 | no |
| c3 | 4g | together-ls | 2 | 5800–5858 | backup 2256–2280; restore 1772–1788; ls 1771–1790 | 3891–3938 | 4096 | no |
| c3 | 4g | restore | 2 | 1772–1790 |  | 1744–1762 | 4096 | no |
| f1 | 2g | backup | 1 | 134 |  | 128 | 368 | no |
| f1 | 2g | snapshots | 1 | 134 |  | 128 | 141 | no |
| f1 | 2g | ls | 1 | 134 |  | 128 | 177 | no |
| f1 | 2g | estimate | 1 | 187 |  | 175 | 256 | no |
| f1 | 2g | together-ls | 1 | 457 | backup 134; restore 189; ls 134 | 385 | 760 | no |
| f1 | 2g | together-estimate | 1 | 511 | backup 134; restore 188; estimate 189 | 385 | 789 | no |
| f1 | 2g | restore | 1 | 188 |  | 171 | 568 | no |
| f2 | 2g | backup | 1 | 134 |  | 128 | 771 | no |
| f2 | 2g | snapshots | 1 | 134 |  | 128 | 141 | no |
| f2 | 2g | ls | 1 | 134 |  | 128 | 182 | no |
| f2 | 2g | estimate | 1 | 208 |  | 199 | 267 | no |
| f2 | 2g | together-ls | 1 | 475 | backup 134; restore 207; ls 134 | 385 | 1593 | no |
| f2 | 2g | together-estimate | 1 | 547 | backup 134; restore 207; estimate 206 | 412 | 1593 | no |
| f2 | 2g | restore | 1 | 206 |  | 194 | 919 | no |
| f3 | 2g | backup | 3 | 134 |  | 128 | 2048 | no |
| f3 | 2g | snapshots | 3 | 134 |  | 128 | 141–142 | no |
| f3 | 2g | ls | 3 | 134 |  | 128 | 166–172 | no |
| f3 | 2g | estimate | 3 | 286–288 |  | 277–278 | 336–338 | no |
| f3 | 2g | together-ls | 2 | 612–617 | backup 134; restore 344–349; ls 134 | 408–417 | 2048 | no |
| f3 | 2g | restore | 1 | 337 |  | 320 | 2048 | no |
| x1 | 4g | backup | 1 | 2064 |  | 2051 | 4096 | no |
| x1 | 4g | snapshots | 1 | 134 |  | 128 | 141 | no |
| x1 | 4g | ls | 1 | 1643 |  | 1607 | 2382 | no |
| x1 | 4g | estimate | 1 | 1858 |  | 1849 | 2598 | no |
| x1 | 4g | together-ls | 1 | 5348 | backup 2064; restore 1641; ls 1642 | 3543 | 4096 | no |
| x1 | 4g | restore | 1 | 1857 |  | 1848 | 4096 | no |
| s | 2g | snapshots-11 | 1 | 134 |  | 128 | 142 | no |
| s | 2g | snapshots-101 | 1 | 134 |  | 128 | 142 | no |
| s | 2g | snapshots-1001 | 1 | 134 |  | 128 | 142 | no |
| s | 2g | snapshots-3001 | 1 | 134 |  | 128 | 142 | no |

### Two CPUs, two rayon threads (cell c2, container, 2 GB)

| Setting | Scenario | Runs | Sum of process peaks (MB) | Container, without cache (MB) |
|---|---|---|---|---|
| default | backup | 3 | 687–689 | 627–671 |
| default | ls | 3 | 539–542 | 449–517 |
| default | together-ls | 3 | 1764–1771 | 1034–1170 |
| default | restore | 3 | 539–542 | 519–524 |
| --cpus 2 | backup | 1 | 689 | 679 |
| --cpus 2 | ls | 1 | 539 | 472 |
| --cpus 2 | together-ls | 1 | 1771 | 1170 |
| --cpus 2 | restore | 1 | 541 | 521 |
| RAYON_NUM_THREADS=2 | backup | 1 | 686 | 679 |
| RAYON_NUM_THREADS=2 | ls | 1 | 543 | 496 |
| RAYON_NUM_THREADS=2 | together-ls | 1 | 1762 | 1040 |
| RAYON_NUM_THREADS=2 | restore | 1 | 540 | 523 |

### Normal chunks (k1) and small chunks (k2), same chunk count

| File size | Chunks | Where | Scenario | Runs | Sum of process peaks (MB) | Container, without cache (MB) |
|---|---|---|---|---|---|---|
| 64 MiB, normal chunks | 42 | macOS | backup | 1 | 199 | - |
| 64 MiB, normal chunks | 42 | macOS | together-ls | 1 | 607 | - |
| 64 MiB, normal chunks | 42 | macOS | restore | 1 | 285 | - |
| 64 MiB, normal chunks | 42 | container 2g | backup | 1 | 134 | 128 |
| 64 MiB, normal chunks | 42 | container 2g | together-ls | 1 | 408 | 385 |
| 64 MiB, normal chunks | 42 | container 2g | restore | 1 | 157 | 142 |
| 256 MiB, normal chunks | 165 | macOS | backup | 1 | 293 | - |
| 256 MiB, normal chunks | 165 | macOS | together-ls | 1 | 957 | - |
| 256 MiB, normal chunks | 165 | macOS | restore | 1 | 641 | - |
| 256 MiB, normal chunks | 165 | container 2g | backup | 1 | 134 | 128 |
| 256 MiB, normal chunks | 165 | container 2g | together-ls | 1 | 776 | 494 |
| 256 MiB, normal chunks | 165 | container 2g | restore | 1 | 586 | 555 |
| 1024 MiB, normal chunks | 650 | macOS | together-ls | 1 | 1865 | - |
| 1024 MiB, normal chunks | 650 | macOS | restore | 1 | 1430 | - |
| 1024 MiB, normal chunks | 650 | container 2g | together-ls | 1 | 1543 | 1271 |
| 1024 MiB, normal chunks | 650 | container 2g | restore | 1 | 1339 | 1309 |
| 2048 MiB, normal chunks | 1,339–1,382 | macOS | backup | 3 | 369–374 | - |
| 2048 MiB, normal chunks | 1,339–1,382 | macOS | together-ls | 3 | 1790–1981 | - |
| 2048 MiB, normal chunks | 1,339–1,382 | macOS | restore | 3 | 1400–1626 | - |
| 2048 MiB, normal chunks | 1,339–1,382 | container 2g | backup | 3 | 233–252 | 218–240 |
| 2048 MiB, normal chunks | 1,339–1,382 | container 2g | together-ls | 3 | 1684–1702 | 1282–1291 |
| 2048 MiB, normal chunks | 1,339–1,382 | container 2g | restore | 3 | 1317–1354 | 1298–1330 |
| 4096 MiB, normal chunks | 2,795 | macOS | together-ls | 1 | 1774 | - |
| 4096 MiB, normal chunks | 2,795 | macOS | restore | 1 | 1553 | - |
| 4096 MiB, normal chunks | 2,795 | container 2g | together-ls | 1 | 1621 | 1325 |
| 4096 MiB, normal chunks | 2,795 | container 2g | restore | 1 | 1351 | 1316 |
| 2048 MiB, small chunks | 1,339–1,382 | macOS | backup | 3 | 150 | - |
| 2048 MiB, small chunks | 1,339–1,382 | macOS | together-ls | 3 | 432–435 | - |
| 2048 MiB, small chunks | 1,339–1,382 | macOS | restore | 3 | 144 | - |
| 2048 MiB, small chunks | 1,339–1,382 | container 2g | backup | 3 | 134 | 128 |
| 2048 MiB, small chunks | 1,339–1,382 | container 2g | together-ls | 3 | 402 | 385 |
| 2048 MiB, small chunks | 1,339–1,382 | container 2g | restore | 3 | 134 | 128 |
