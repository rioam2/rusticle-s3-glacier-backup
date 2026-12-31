# Roll back tampered storage

If someone used a stolen backup key to delete or overwrite your backups, an AWS admin can return the storage to how it was at a chosen time. A stolen backup key can't permanently delete anything, so the older versions are still there.

**Act quickly.** AWS keeps deleted and replaced data for the recovery window, 90 days by default, counted from the moment it was deleted or replaced. In the cold buckets, data stays at least until its lock ends, which can be later. Nothing keeps it after both have passed.

Do this on your own computer, never in Rusticle's container. `scripts/check-s3.sh` runs the commands below after an attack on a local test server. They haven't been run against real AWS.

## What you need

- AWS admin credentials. The rollback needs permission to list, delete and copy object versions and to bypass the lock (`s3:BypassGovernanceRetention`).
- Rusticle's repository with the Terraform state, a current [AWS CLI 2](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html) and [jq](https://jqlang.org).
- The repository password and [rustic 0.12.0](https://github.com/rustic-rs/rustic/releases/tag/v0.12.0), for the check at the end.

## 1. Disable the stolen key

Find its ID. If the user has two keys and you don't know which was stolen, treat both as stolen.

```sh
aws iam list-access-keys --user-name rusticle-backup
```

If you kept your own user names, `terraform output user_names` prints them. Deactivate the key. Don't delete it yet: a deactivated key stops working, but can still be identified in AWS's logs.

```sh disable
aws iam update-access-key --user-name rusticle-backup --access-key-id '<access key ID>' --status Inactive
```

Then block the whole user. A key can create temporary credentials that last up to 36 hours, and AWS says that stopping those takes a change to the user's permissions.

```sh disable
aws iam put-user-policy --user-name rusticle-backup --policy-name rusticle-blocked \
  --policy-document '{"Version": "2012-10-17", "Statement": [{"Effect": "Deny", "Action": "*", "Resource": "*"}]}'
```

AWS can take a short while to apply both everywhere.

Now stop Rusticle with `docker compose stop`, so that it changes nothing during the rollback. If the container or the NAS may be compromised, don't start it again: set up a clean one after the rollback.

## 2. Choose the time

The rollback undoes every change made after the time you choose, in every storage class. Choose a time:

- **Before the key could have been stolen,** not only before the first damage you noticed. Backups made after that time aren't lost, only hidden.
- **Within the recovery window.** Further back, AWS may already have removed older versions. The rollback then hides such a file, because it looks as if it was created later. If older versions are about to expire, start at once: one that expires while the rollback runs can't be brought back.
- **When no backup or maintenance was running,** so that you don't return to a half-finished one.

The alert email, the run history in Rusticle and the dates in the S3 console (turn on **Show versions**) help to find it. Write it in UTC, like `2026-12-20T10:00:00Z`. AWS records whole seconds, and changes made in the chosen second itself are kept.

## 3. Preview

In an empty folder, with your admin credentials:

```sh preview
terraform -chdir='<Rusticle folder>/terraform' output -raw settings_block >settings.json
sh '<Rusticle folder>/scripts/rollback.sh' preview settings.json '<time>' preview.txt
```

This changes nothing on AWS. It shows every change needed in the hot, cold and settings buckets, one per line, and saves the list in `preview.txt`:

| Change | Meaning |
|---|---|
| `remove delete marker` | The file was deleted later. Removing the marker brings it back. |
| `hide` | The file was created later. It gets a delete marker, but its data stays for the recovery window. |
| `copy back` | Hot and settings buckets: the file was overwritten later, or uploaded again in an archive storage class. Its older version is copied on top, and the newer one stays underneath. |
| `DELETE FOREVER` | Cold buckets: this newer version covers an older one. Archived data can't be copied without a thaw, so the newer version is permanently deleted. `uncovers` names the older version. |

**Check each `DELETE FOREVER`.** Only these can't be undone. rustic names every file except `config` after its contents, so it never replaces one with different contents. Each of these versions should therefore date (`made`) from the attack. If one doesn't, choose another time. `config` changes only when someone changes the repository's own settings. An identical file that was uploaded again isn't listed.

If the preview is wrong, make another one with a new file name.

## 4. Apply

```sh apply
sh '<Rusticle folder>/scripts/rollback.sh' apply preview.txt
```

It makes only the changes in the preview, then looks again and says `Done`.

- **If the storage has changed since the preview** in a way that needs other changes, it stops before the first one. Someone may still have access: check step 1, then make a new preview.
- **If it fails or is interrupted partway,** run the same command again. It does what is left.

Files it hides count as deletions, so the mass-deletion alarm may send another email. AWS still charges the minimum storage duration for the versions it deletes.

## 5. Replace the key

Unblock the user and create a new backup key. Then enter it in Rusticle's settings, under "Replace the backup key":

```sh replace
aws iam delete-user-policy --user-name rusticle-backup --policy-name rusticle-blocked
aws iam create-access-key --user-name rusticle-backup
```

If the stolen key made temporary credentials, unblocking the user makes them work again until they expire. Unless you know it made none, wait 36 hours after step 1 before this step.

When you no longer need the stolen key to trace what happened, delete it:

```sh replace
aws iam delete-access-key --user-name rusticle-backup --access-key-id '<access key ID>'
```

## 6. Clear the cache and check the repositories

rustic keeps a local cache of the hot bucket, which may hold tampered files. Clear it on every computer that has used the repositories. On Linux:

```sh cache
rm -rf "${XDG_CACHE_HOME:-$HOME/.cache}/rustic"
```

On macOS, it is `~/Library/Caches/rustic`. For Rusticle's container, remove the container and create it again, after clearing any folder you mounted for the cache.

Then check the repository of each storage class you use. Connect rustic with steps 1 to 3 of [Restore without Rusticle](../restore-without-rusticle.md), and run:

```sh check
rustic check
```

It must finish without errors. It reads the hot bucket and compares it with the list of files in the cold one, but doesn't read archived contents. To be sure of those, restore some files and compare them. Delete the restore key afterwards.

Start Rusticle only when this succeeds. The next backup saves the files that changed since the chosen time.
