# What protects your backups, and what doesn't

Rusticle assumes that its backup key can be stolen. That key can add, hide and overwrite data, but can't permanently delete a version, read archived data, change bucket settings or archive the files that must stay readable. AWS therefore keeps what a thief deletes or replaces, and [a rollback](roll-back-tampered-storage.md) brings it back.

## Limits of the recovery window

AWS keeps deleted and replaced data for the recovery window, 90 days by default (`recovery_window_days`).

- **It starts when data is deleted or replaced, not when you notice.** After it, AWS removes the old versions for good, so act on every alert quickly.
- **Damage nobody notices outlives it.** The window protects you only if something tells you in time.
- **The lock doesn't replace it.** In the cold buckets, data can't be permanently deleted for 90 days after upload, or 180 for Deep Archive. Locked versions can outlive the window, because AWS keeps them until their lock ends. Data whose lock has ended is protected only by the window. Hot and settings buckets have no lock.
- **It doesn't stop an AWS admin.** Someone with your admin credentials can bypass the lock, shorten the window and delete everything. Protect that login with multi-factor authentication, and keep it off the NAS.
- **It doesn't keep data secret.** Someone with the backup key can read the hot buckets and the settings copy, which are encrypted with the repository password. Someone who controls the container has that password and can read your source folders.
- **It can't tell good backups from bad ones.** If ransomware encrypts files on the NAS, the next backup saves the encrypted files. Restore from a snapshot made before that. A rollback isn't needed.

## What the alarms miss

The mass-deletion alarm counts delete markers in the cold buckets, and fires above 500 a day by default. It misses:

- **Slow deletion.** Someone who deletes fewer files a day than the threshold never sets it off.
- **Overwritten files.** They create no delete marker. Only Rusticle's weekly maintenance check is designed to find them.
- **The hot and settings buckets.** No alarm watches them.

The missed-backup alarm fires only when no plan at all makes a snapshot. A thief can keep it quiet by uploading any file under `snapshots/`.

**If the container itself is compromised, neither the mass-deletion alarm nor the maintenance check can be relied on.** An attacker there can delete slowly, and can make Rusticle report that all is well.

## Limits of a rollback

- It returns to a time you choose, so it is only as good as that choice. AWS dates a file uploaded in parts by when its upload started. A thief can use this to make a version look up to a day older than it is, so choose a time before the key could have been stolen.
- It can't bring back versions that AWS has already removed.
