# Restore without Rusticle

Your backups are ordinary [rustic](https://rustic.cli.rs) repositories, so you can restore from every storage class with plain rustic. Archived data must be thawed first, which rustic can't do by itself. [thaw.sh](../scripts/thaw.sh) does that. It is one file and needs nothing else from this project.

If you have your recovery kit, follow the steps in it instead. They are the same, with your bucket names filled in.

**These steps are tested against a local server that stands in for AWS, but not yet on real AWS** ([issue #49](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/49)). Until they are, keep another copy of your data.

<!-- The recovery kit is made from the text below, by internal/service/recovery_kit.go. It leaves
out what is marked "guide only" and adds what is in comments marked "kit only". -->

## What you need

<!-- guide only -->
- The **repository password**. Without it, nobody can recover the data.
- The **settings block**, which names the region and each storage class's hot and cold buckets. With the Terraform state, `terraform output -raw settings_block` prints it again. Otherwise, find the bucket names in the AWS console.
- [thaw.sh](../scripts/thaw.sh), saved in a new, empty folder that you will work in.
<!-- end -->
<!-- kit only
- **This kit**, saved as `rusticle-recovery-kit.txt` in a new, empty folder that you will work in.
-->
- **AWS admin access**, to create a restore key.
- A Linux or macOS computer with enough free disk space for the files, and on it:
  - [rustic 0.12.0](https://github.com/rustic-rs/rustic/releases/tag/v0.12.0), the version these steps are tested with. Unpack the release for your computer and move the program `rustic` to a folder on your `PATH`, such as `/usr/local/bin`. `rustic --version` then prints `rustic 0.12.0`. If macOS refuses to open it, Apple explains [how to allow it](https://support.apple.com/guide/mac-help/mh40616/mac).
  - a current [AWS CLI 2](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html)

Each storage class is a separate repository. Follow the steps once for each one you restore from.

| Storage class | In the settings block | Steps | Thaw speeds, with AWS's typical times |
|---|---|---|---|
| Instant Retrieval | `GLACIER_IR` | Skip steps 5 and 6 | No thaw needed |
| Flexible Retrieval | `GLACIER` | All | `Bulk` 5 to 12 hours, `Standard` 3 to 5 hours, `Expedited` 1 to 5 minutes for all but the largest packs |
| Deep Archive | `DEEP_ARCHIVE` | All | `Bulk` up to 48 hours, `Standard` up to 12 hours |

AWS charges for retrieving data, for keeping thawed copies and for downloading. Faster thaws cost more, and downloading is often the largest part. Check [AWS's prices](https://aws.amazon.com/s3/pricing/) before a large restore.

## 1. Create a restore key

Run this with your AWS admin credentials, in a separate terminal or in AWS CloudShell. It prints an access key ID and a secret access key.

```sh admin
aws iam create-access-key --user-name rusticle-restore
```

If your restore user has another name, for example because you adopted an existing setup, use that name here and in step 8. With the Terraform state, `terraform output user_names` prints it. Otherwise, find it in the AWS console.

If that user is gone too, create one that may list both buckets, read their objects, and thaw (`s3:RestoreObject`) those in the cold bucket.

## 2. Enter the keys and names

On the computer that will hold the files, open a terminal in the folder you will work in. Start `bash`, and use this same terminal for every remaining step except the last.

Only root can give files back to other users. To keep their owners, start `sudo bash` instead. Otherwise all restored files belong to you: rustic warns `setting User/Group failed` for the others, but still finishes.

<!-- kit only
Take the thaw script out of this kit. It is printed at the end, so you can also copy it into a file named `thaw.sh` by hand.

```sh kit
awk '/^```/ { on = 0 } on; /^```thaw.sh/ { on = 1 }' rusticle-recovery-kit.txt >thaw.sh
```
-->

Paste these lines **one at a time**. They ask for the restore key and the repository password. The secrets aren't shown, saved in the shell's history or put on a command line.

```sh
printf 'Access key ID: '; read -r AWS_ACCESS_KEY_ID
printf 'Secret access key: '; read -rs AWS_SECRET_ACCESS_KEY; echo
printf 'Repository password: '; read -rs RUSTIC_PASSWORD; echo
```

Then hand them to the programs you will run:

```sh
export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY RUSTIC_PASSWORD
unset AWS_SESSION_TOKEN AWS_PROFILE
```

<!-- guide only -->
Replace the values in angle brackets with those from the settings block:

```sh
export AWS_REGION='<region>'
hot='<hot bucket>'
cold='<cold bucket>'
```
<!-- end -->
<!-- kit only
Run **only the lines for the storage class you are restoring from**.
{{range .Repositories}}
{{.Name}}:

```sh {{.Class}}
export AWS_REGION='{{$.Region}}'
hot='{{.Hot}}'
cold='{{.Cold}}'
```
{{end}}-->

## 3. Connect rustic

This writes `rustic.toml`, which rustic reads from the current folder. It holds no secrets.

```sh
cat >rustic.toml <<END
[repository]
repository = "opendal:s3"
repo-hot = "opendal:s3"

[repository.options]
region = "$AWS_REGION"
root = "/"

[repository.options-hot]
bucket = "$hot"

[repository.options-cold]
bucket = "$cold"
END
rustic snapshots
```

If the repository was made without Rusticle and is in a subfolder of its buckets, put that folder in `root`.

## 4. Choose what to restore

Copy the ID of a snapshot from the list. To restore only one folder, add a colon and its path, for example `1a2b3c4d:/photos/2024`.

```sh
snapshot='<snapshot ID>'
```

`rustic ls "$snapshot"` shows its files.

## 5. List the packs to thaw

Skip this step for Instant Retrieval.

rustic stores files in packs, and AWS thaws whole packs. This dry run downloads no files. It writes the packs that the restore needs to `packs.txt`.

```sh archived
: >packs.txt
rustic --dry-run --dry-run-warmup --warm-up-batch 100 \
  --warm-up-command "sh -c 'for p; do echo \$p; done >>packs.txt' sh %paths" \
  restore "$snapshot" restored
```

## 6. Thaw them

Skip this step for Instant Retrieval.

Choose the speed from the table above, and a thaw window long enough for the slowest thaw and then the whole download. The window is the number of days the packs stay readable.

```sh archived
sh thaw.sh "$cold" packs.txt --speed Bulk --days 7
```

The script requests every thaw, then checks every 5 minutes and says when everything is readable. You can stop it or lose the connection, because the thaws carry on at AWS. Run it again with the same list to continue. It requests only packs that still need it. In a new terminal, repeat steps 2 and 4 first.

Running it again changes neither the speed nor the window of thaws already requested.

## 7. Restore

```sh
rustic restore "$snapshot" restored
```

The restore is complete only if rustic prints `restore done`. The files are in the folder `restored`.

If it was interrupted, run it again. It continues in the same folder. If it fails because the thaw window has closed, which AWS reports as `InvalidObjectState`, repeat steps 5 to 7. The new list has only the packs still needed.

## 8. Delete the restore key

With your AWS admin credentials again, and the access key ID from step 1:

```sh admin
aws iam delete-access-key --user-name rusticle-restore --access-key-id '<access key ID>'
```

Then close the terminal from step 2, which still holds the key and the password.

## If the hot bucket is lost

The hot bucket holds copies of everything except the files' contents, so that rustic can work without a thaw. The cold bucket holds all of it too, so no data is lost. Bringing the hot bucket back is a manual job for an AWS admin:

- **If its contents were deleted recently,** [roll it back](guides/roll-back-tampered-storage.md). AWS keeps the older versions for the recovery window, 90 days by default.
- **Otherwise, use the cold bucket.** Thaw every object in it, not only the packs listed in step 5, because you can't tell beforehand which packs hold the folder structure. `thaw.sh` handles only packs, so request `config` and everything under `keys/`, `index/` and `snapshots/` in the AWS console or with `aws s3api restore-object`. Instant Retrieval needs no thaw. When all of it is readable, choose one:
  - **To restore files only,** leave out `repo-hot`, `[repository.options-hot]` and its `bucket` line in step 3, and skip steps 5 and 6.
  - **To rebuild the hot bucket,** copy everything except `config` from the cold bucket to an empty hot bucket in the `STANDARD` storage class. Then run `rustic init --hot-only` with a key that can write to it, which creates the hot bucket's own `config`. `rustic check` names packs that needn't be in the hot bucket. They do no harm to a restore, but cost storage.
