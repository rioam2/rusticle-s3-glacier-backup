# Rusticle

Rusticle will back up a NAS to AWS Glacier storage classes and restore from them, using [rustic](https://rustic.cli.rs) underneath. It is at an early stage: you can set an admin password, connect it to AWS, save a recovery kit, create plans that back up on their own schedules, and get alerts when a backup goes wrong. It can't restore from its own pages yet; the recovery kit explains how to restore with rustic. The [design](docs/specs/2026-12-19-rusticle-design.md) describes what it will do.

> [!WARNING]
> **Rusticle isn't proven on real AWS yet, so keep another copy of your data.** Backups and the restore steps are tested against a local server that stands in for AWS, which [can't prove everything](docs/research/s3-test-server.md#what-the-test-server-cant-prove). The checks on real AWS, such as restoring from each storage class, are still open in [issue #49](https://github.com/rioam2/rusticle-s3-glacier-backup/issues/49).

Rusticle is an independent project. It is not affiliated with, or endorsed by, the rustic project.

## Run it

You need Docker with Compose. You don't need an AWS account.

```sh
docker compose up --build --wait
```

Open `http://<address of your NAS>:8080`, or <http://localhost:8080> on the same computer. If port 8080 is taken, put `RUSTICLE_PORT=8081` before the command.

The first page asks for a one-time code. It proves that you control the container, so nobody else on your network can claim the install. Find it in the log:

```sh
docker compose logs rusticle
```

Then choose the admin password. The code changes with each start until then, and is useless afterwards.

The next step connects Rusticle to AWS, which needs the [storage](#create-the-storage-on-aws) and a [backup key](#keys-and-the-settings-block). You can stop here and sign in again once you have them. The last step is to save the [recovery kit](#the-recovery-kit).

To back something up, mount its folder read-only under `/source`, as the example in [compose.yaml](compose.yaml) shows, and start the container again. Then create a plan under Plans. A folder can be in only one plan, and for now all plans use the same storage class.

Plans run every night at 02:00 unless you choose another time or a day of the week. Schedules use the container's time zone, which is UTC unless you put `TZ=Europe/Berlin`, or your own zone, before the command or in a `.env` file. Backups run one at a time, so a plan whose time comes during another backup waits for it. A backup that was due while Rusticle was stopped is made up for when it starts, [once for each plan](#when-a-backup-doesnt-finish).

Rusticle never backs up its own config folder. It recognizes it by the file `.rusticle-config-folder`, so any folder that contains that file is skipped, including a copy of the config folder.

Inside the container the port is always 8080, and the image's health check uses it. Change the published port, not `-listen`.

`docker compose down` stops it. Add `-v` to also delete its database.

## Keep it safe

**Never expose Rusticle to the internet.** Don't forward its port on your router. To reach it from outside, use a VPN.

**Plain HTTP can be read by others on your network**, including the admin password when you type it and the recovery kit when you download it. Every page warns that it uses plain HTTP, but not about these. Use HTTPS if you don't trust everyone on your network: put Rusticle behind a reverse proxy that has a certificate.

Sessions end after 12 hours without activity, whenever Rusticle restarts, and when the [admin password changes](#change-or-reset-the-admin-password). Five wrong codes or passwords in a row pause further attempts from that address for five minutes. Some Docker setups, such as Docker Desktop, hide the addresses of computers on your network. All of them then share one limit.

### Change or reset the admin password

To change it, open Settings, then Security. You need the current password. This browser stays signed in, and every other one is signed out.

If you forgot it, reset it on the NAS, in the folder with your Compose file. Rusticle keeps running:

```sh
docker compose exec rusticle rusticle reset-password
```

It asks for the new password twice without showing it, and signs every browser out. Your backups, keys and settings are not touched. If you don't use Compose, run this with the name of your container:

```sh
docker exec -it <container> rusticle reset-password
```

Without a terminal, such as in a script, give the password as one line of input with `-i` instead of `-it`:

```sh
docker exec -i <container> rusticle reset-password <new-password.txt
```

It doesn't accept the password as an argument, because other users of the NAS could see it in the list of processes. The admin password only protects Rusticle's pages. It has nothing to do with the repository password, which can't be changed here.

### Reverse proxy

Tell Rusticle the address of your proxy, as a list of addresses or networks separated by commas:

```yaml
services:
  rusticle:
    command: ["-trusted-proxies", "172.18.0.5"]
```

Rusticle then believes its `X-Forwarded-For` and `X-Forwarded-Proto` headers, which the proxy must set. Without this, all users share one limit on wrong passwords, and session cookies aren't limited to HTTPS. List only proxies: anyone else at a listed address could get around the limit.

### The recovery kit

Setup generates the repository password, which encrypts your backups, and ends once you confirm that you saved the recovery kit. The kit is one text file with everything you need to get your data back after losing the NAS, except the login to your AWS account:

- the repository password, without which nobody can recover the data
- the settings block
- the commands for making new AWS keys; it holds no keys itself
- the steps for restoring every storage class with plain rustic, and the thaw script they use

**Don't keep the kit or your AWS login only on the NAS.** That includes a password manager that runs on the NAS. Anyone who has the kit and an AWS key that can read your data can restore everything, so keep it private too.

To download it again, open Settings and enter the admin password.

### The settings copy

Rusticle saves a copy of your plans and settings to the settings bucket on AWS after every change, so that they aren't lost with the NAS. The overview shows when the last good copy was saved, and warns when it is behind. **This version can't set itself up from the copy yet.** A later one will, with the recovery kit.

- **It holds** each plan with its folders, exclusions, schedule, storage class, containers to stop, their time limit and what happens at a late start, the upload limit, the Docker endpoint, the time zone, and whether a [large drop in files](#when-files-go-missing) is still unconfirmed.
- **It never holds** the repository password, AWS keys, the webhook's address, the admin password or run history.
- **It is encrypted** with a key made from the repository password, so the recovery kit is enough to read it. Someone with only the backup key can replace it, but can't read or forge it.
- **A save that fails blocks nothing.** Backups go on, and Rusticle tries again after 1, 5 and 15 minutes, and then every hour. If that doesn't help within an hour, you get an alert.
- **Rusticle only replaces the copy that it saved last.** If something else changed the copy, such as a second install on the same storage, Rusticle leaves it alone and sends an alert that says what to do.

### Watch, limit and cancel backups

- **Runs lists every backup** with its result, duration, data added and log. Runs are kept for a year and full logs for 30 days. The logs are in the `logs` folder of the config folder.
- **A running backup shows how far it is.** The time left only shows once the speed has been steady for about 10 minutes, because unchanged files go by much faster than uploads.
- **You can cancel a backup** that runs or waits. Your stored backups are not affected, and what was already uploaded is used by the next backup, except for up to about the last 5 minutes. Rusticle doesn't try a cancelled backup again before the plan's next time.
- **To limit the upload speed**, open Settings, Backups. One limit applies to the whole install, from the next backup on. About the first 64 MiB still go out at full speed, and so may that much after a pause.

### Stop containers during a backup

Databases should not write while they are copied. If you give Rusticle access to Docker, a plan can stop containers for its backup and start them again in the right order, after 2 hours at the latest unless you change that. If Rusticle crashes meanwhile, it starts them when it starts again. This is off by default. Use a restricted socket proxy and not the raw Docker socket, which would give Rusticle control over the whole NAS. [Stop containers during a backup](docs/guides/stop-containers.md) has the proxy's configuration and what to expect.

### When a backup doesn't finish

- **A backup that fails is tried again** after 5 minutes, then 15 minutes, then an hour. The failure shows at once, and the alert is sent when no retry is left. If the plan runs for another reason meanwhile, that counts as the retry. Rusticle doesn't retry what that can't fix: a missing or empty folder, or a key that AWS rejects.
- **Plans that [stop containers](docs/guides/stop-containers.md) are never retried or made up for**, so that nothing goes down in the daytime. They wait for their next time, also if another backup is running at theirs, unless you let them run late.
- **Backups that were missed or cut off while Rusticle was stopped** are made up for when it starts, once for each plan. You get an alert about one that was cut off.
- **A backup that makes no progress for an hour is stalled:** it reads and sends nothing, or none of its uploads arrives. You get an alert, and Rusticle doesn't stop it. Cancel it if it doesn't go on, because other backups wait behind it.
- **If Rusticle can't write to its database**, for example because the disk is full, it starts no backup, reports itself unhealthy and sends an alert. Containers that a running backup has stopped start again at once. Once it can write again, it goes on by itself.

### When files go missing

A disk that isn't mounted often leaves an empty folder behind. So that this never counts as a good backup, Rusticle checks twice:

- **Before a backup, every folder of the plan must be there.** The backup fails if one is missing, doesn't answer within a minute, or is empty although the previous snapshot has files in it. If the folder is meant to be empty, choose **Back up anyway**. That counts for one run: its retries and later scheduled backups are checked again.
- **After a backup, a drop of 10% or more is a warning.** Rusticle compares the number of files and their total size with the plan's last snapshot that passed this check, and either drop is enough. The snapshot is kept, you get an alert, and the drop stays under the bell until it is settled.

A plan with a large drop must not lose older snapshots, so its retention stops. It may go on once you confirm the drop or a later backup has the files again. Another backup with the same files missing changes nothing. This version doesn't remove snapshots yet, so for now nothing else happens.

The first backup after you change a plan's folders or exclusions isn't compared, and later ones are compared with it. The first one after upgrading from a version without this check compares only the number of files.

**Why 10%:** it notices one missing disk out of ten that hold about the same. Few people delete that much between two backups, and a false alarm costs one click. Smaller losses go unnoticed, and so does a slow loss over many backups. Files that can't be read count as missing.

### When a plan is late

The overview shows for each plan whether it is protected, and names every plan that isn't. A plan is late when none of its backups has succeeded within its interval, a day or a week, plus **12 hours**. So a nightly plan is late a day and a half after its last good backup, and a weekly one after seven and a half days. Each late plan sends an alert of its own.

- **Why 12 hours?** All three retries of a failed backup take less than two hours, and the rest leaves room for waiting behind other backups. A nightly backup that fails at 02:00 is reported the same afternoon, not a day later.
- A backup with warnings counts as a success, also one with a [large drop in files](#when-files-go-missing).
- For a plan that is new, was just enabled or has a new schedule, the time counts from that moment. A disabled plan is never late.
- A plan's first backup may take days, so the plan isn't late while it runs. Other plans that wait behind it are, and their alerts name it.
- After the NAS was off, plans show as late until the backups they missed are done. An alert is sent only if that fails or takes more than 12 hours.

### Alerts from Rusticle

Rusticle sends an alert when a backup fails, ends with warnings, is cut off or stalls, when a container that a backup stopped [doesn't start again](docs/guides/stop-containers.md#what-to-expect), when a plan is [late](#when-a-plan-is-late), when the [missed-backup alarm on AWS](#alerts-from-aws) can't reach you, when the [settings copy](#the-settings-copy) can't be saved, and when it can't write to its database. Alerts go to the same AWS email as [those from AWS](#alerts-from-aws), and to a webhook if you enter one under Settings, Alerts. Send a test alert there before you need one. It says whether AWS and the webhook accepted it, which doesn't prove that it arrived.

- **An alert about the same problem of the same plan is sent again after 3 days at the earliest.** Another error, a file that wasn't skipped before, a drop in files that got larger, or containers that had to start before the backup ended is a new problem and is sent at once. So is a failure after a backup that worked, and warnings after a backup without any.
- **An alert about a late plan, the alarm on AWS or the settings copy is sent only once,** and again only if the problem comes back after it was over.
- **An alert about containers that didn't start again is sent after each backup that leaves some stopped.**
- An alert that isn't accepted is sent again after 1, 5 and 15 minutes, and then every hour for 3 days. If a backup goes on or the database can be written again before that, the alert says that the problem is over. Until an alert is accepted, the failure shows under the bell and in the settings. Backups never wait for alerts.
- Alerts name the install by the container's host name, which is `hostname` in [compose.yaml](compose.yaml).
- Besides AWS, Rusticle contacts only the webhook and, if you supply one, the Docker endpoint. It sends no telemetry.

The webhook gets a `POST` request with this JSON body, and accepts it by answering with any status from 200 to 299 within 10 seconds:

```json
{
  "event": "run",
  "install": "rusticle",
  "time": "2026-12-19T02:53:10Z",
  "plan": "Photos",
  "run": 42,
  "result": "failed",
  "title": "The backup failed",
  "text": "rustic, which makes the backups, ended with an error. Your stored backups are not affected. …"
}
```

`time` is in UTC. These are the events:

| `event` | Sent when | Fields |
|---|---|---|
| `run` | A backup went wrong | All. `result` is `failed`, `succeededWithWarnings` or `interrupted` |
| `containers` | Containers that a backup stopped didn't start again, or Docker hasn't answered for 5 minutes | No `result` |
| `stalled` | A backup makes no progress | No `result` |
| `late` | No backup of a plan has succeeded for too long | No `run` or `result` |
| `alarm` | The missed-backup alarm on AWS is off | No `plan`, `run` or `result` |
| `address` | An address for AWS's alerts is not confirmed | No `plan`, `run` or `result` |
| `settings` | The settings copy could not be saved for an hour, or something else changed it | No `plan`, `run` or `result` |
| `database` | Rusticle can't write to its database | No `plan`, `run` or `result` |
| `test` | You sent a test alert | No `plan`, `run` or `result` |

Later versions may add fields and events.

The address can be on your home network, and can start with `http://`. Use `https://` for anything outside it, with a certificate that public authorities trust. Rusticle doesn't follow redirects. Because such addresses often contain a password, it stores the address encrypted and never shows or logs it.

### The encryption key

Rusticle encrypts the secrets it stores. It makes the key on first start, as `encryption.key` in the config folder, and only root can read it.

**The limit of this default: anyone who copies the whole config folder has both the key and the secrets, and can decrypt them.** That includes backups of the config folder. To keep the key elsewhere, supply it as a Docker secret before the first start:

```sh
(umask 077 && openssl rand -base64 32 > /path/outside/the/config/folder/rusticle_key)
```

```yaml
services:
  rusticle:
    command: ["-key-file", "/run/secrets/rusticle_key"]
    secrets: [rusticle_key]
secrets:
  rusticle_key:
    file: /path/outside/the/config/folder/rusticle_key
```

To move an existing install to a Docker secret, use the content of its `encryption.key` as the secret, then delete that file.

Keep the key. Rusticle refuses to start if the key is missing or isn't the one its database was made with, and never replaces it, because the stored secrets would be lost.

Some NAS disks, such as Unraid's flash drive, ignore file permissions. If others may be able to read `encryption.key`, Rusticle keeps running and says so in its log and under the bell.

## Create the storage on AWS

You need [Terraform](https://developer.hashicorp.com/terraform/install) 1.7 or later and AWS admin credentials on your own computer. Create `terraform/terraform.tfvars` with your choices, which Git ignores and every later `terraform apply` reads:

```hcl
region      = "eu-north-1"         # choose your region; there is no default
alert_email = "you@example.com"    # where AWS sends alerts and budget warnings
```

Then run this from `terraform/`:

```sh
terraform init
terraform apply
```

It creates a hot and a cold bucket for each storage class: Instant Retrieval, Flexible Retrieval and Deep Archive. Classes that no plan uses hold no data. The state stays in `terraform/` on your computer, so keep it. To keep it on AWS instead, or to apply changes from GitHub Actions, see the optional [remote state and pipeline guide](docs/guides/remote-state-and-pipeline.md).

- Buckets are versioned, private and HTTPS-only. Cold buckets lock data in governance mode for the class's minimum duration: 90, 90 and 180 days.
- Deleted and replaced data is kept for the recovery window, 90 days by default. Change it with `recovery_window_days`.
- Bucket names include your account ID. To use other names, set `bucket_names`.
- Terraform refuses to change a repository's storage class or to destroy its buckets.
- A settings bucket holds Rusticle's encrypted settings copy. It is versioned, private, HTTPS-only and kept for the same recovery window, but has no lock.

If you already back up with rustic to buckets that Terraform created, don't run the commands above. Follow [Adopt an existing setup](docs/guides/adopt-existing-setup.md) instead, which keeps your buckets and users.

### Keys and the settings block

Terraform creates a backup user and a restore user, but no keys, so no secret enters its state. Afterwards it prints:

- `settings_block`: versioned JSON naming the region, each repository's buckets, the settings bucket and the two users. It holds no secrets; paste it into Rusticle. Show it again with `terraform output -raw settings_block`.
- `key_commands`: the exact AWS CLI commands for creating and deleting both keys. Run them with your admin credentials.

The backup key can add and hide data, read the hot buckets and the settings copy, and read bucket settings, alarms and storage metrics. It can't read or thaw archived data, permanently delete a version, change bucket settings, or publish to any topic but Rusticle's alerts. The one archived object it may read is each repository's encrypted `config`, which rustic checks for when it creates a repository. Create a restore key only for a restore, and delete it afterwards: it can read and thaw everything, but can't write or delete.

Paste the settings block and the backup key into Rusticle during setup. It tests them and saves them only if every check passes. The key is stored [encrypted](#the-encryption-key).

- **The test never writes to AWS**, because an object in a locked bucket can't be removed for 90 to 180 days. A missing write permission may therefore only show at the first backup.
- It refuses a key that can list every bucket in the account, permanently delete a version, or thaw archived data. It finds out by asking for objects that don't exist, so nothing is touched.
- Whether the key can read archived data only shows once there is some, so test the connection again in Settings after the first backup.
- It can't tell whether a key may change bucket settings, because trying would risk changing them, or change a lock, because AWS's answer doesn't show it. The script below checks both, and reading archived data too.
- It refuses storage that already holds a repository or a settings copy. This version can't recover an earlier install or connect an existing repository.

To prove these limits in your account, run this with your admin credentials and [jq](https://jqlang.org) after applying:

```sh
scripts/simulate-policies.sh
```

It uses AWS's policy simulator, which checks the users' policies but not bucket policies or the lock.

### Replace the backup key

An AWS user can have two keys at once, so replacing one needs no gap in your backups:

1. Create a new key with your admin credentials, using the command from `key_commands`.
2. In Settings, under Connection to AWS, choose "Replace the backup key" and enter it. Rusticle runs the same checks as during setup, except that the storage may be in use, and saves the key only if all of them pass. Otherwise it keeps the old one.
3. Run a plan, and wait until its backup has succeeded. A backup that was already running finishes with the old key.
4. Deactivate the old key in AWS, then delete it. Rusticle shows both commands. Terraform doesn't manage the keys, so there is nothing to apply.

**If the key was stolen, deactivate it first** and accept a short gap: backups and alert emails fail until the new key is saved. Rusticle doesn't retry a backup that AWS refused, so run its plan again afterwards. Then check whether you need to [roll back the storage](docs/guides/roll-back-tampered-storage.md), which also covers temporary credentials that outlive a deactivated key.

### Alerts from AWS

AWS itself watches the cold buckets, so you hear about trouble even if the NAS is dead. Every alert goes to `alert_email`.

1. **Confirm the email.** AWS sends a confirmation link to `alert_email` after the first apply. Until you click it, no alert arrives.
2. **Turn on cost tracking.** Terraform tags everything it creates with `Project = rusticle`, and the budget counts only tagged costs. In the AWS console, open Billing and Cost Management, then Cost allocation tags, and activate `Project`. It can take a day to appear there after the first apply. Until it is active, the budget stays at $0 and never warns.
3. **Turn on the missed-backup alarm after the first backup has finished.** It starts off, because a first upload can take longer than its window. Add this line to `terraform.tfvars`, then run `terraform apply` again:

   ```hcl
   missed_backup_alarm_enabled = true
   ```

| Alarm | Fires when | Change it with |
|---|---|---|
| `rusticle-missed-backup` | No new snapshot from any plan, in any storage class, for 48 hours. You get another email when backups return. | `missed_backup_window_hours`, at most 168 (CloudWatch's limit of 7 days). Every plan together must produce a snapshot at least this often. |
| `rusticle-mass-deletion` | More than 500 files are deleted from the cold buckets within a day. | `mass_deletion_threshold`. Maintenance deletes files too, so keep it above what a normal prune removes. |
| `rusticle-monthly` budget | Spending reaches 80% of the monthly budget, or is forecast to pass it. | `monthly_budget_usd`, $10 by default. |

Rusticle reads the window and the threshold from AWS, so change them only in Terraform. It also reads whether the missed-backup alarm is on and fires, and whether every address of the alert topic is confirmed. From the first good backup until both are right, the overview says what to do. Rusticle reads all of this once a day, and when you press "Refresh from AWS". If AWS doesn't answer, the overview shows the last values with their date, and Rusticle tries again every 15 minutes.

The window must be longer than the time between two backups of your most frequent enabled plan, or the alarm fires when nothing is wrong. Rusticle warns about that. Because the window can't be longer than 7 days, one plan has to run nightly.

The missed-backup alarm is a backstop for a dead NAS. It can't tell when only one plan or one storage class stops; Rusticle's late-plan alerts cover that.

**What the mass-deletion alarm misses:**

- Slow deletion: someone with the backup key who deletes fewer files a day than the threshold.
- Overwritten files, which create no delete marker. Only Rusticle's weekly maintenance check finds them.
- If the container itself is compromised, neither the alarm nor the maintenance check can be relied on.
- Data whose lock has ended is protected only by the recovery window.

[What protects your backups, and what doesn't](docs/guides/security.md) explains these limits. If your backups were tampered with, [roll back the storage](docs/guides/roll-back-tampered-storage.md).

## Restore without Rusticle

You are never locked in. [Restore without Rusticle](docs/restore-without-rusticle.md) gives the complete steps for every storage class, using plain rustic and a standalone script, [thaw.sh](scripts/thaw.sh), that thaws archived data.

## Upgrades

If a new version changes `terraform/`, run `terraform apply` with it too. Changes to what the keys may do take effect only then.

Before changing the database, a new version copies it to `rusticle.db.v<number>.bak` in the config folder. An older version won't start on a database that a newer one has changed. To go back:

1. Stop Rusticle.
2. Remove `rusticle.db`, and `rusticle.db-journal`, `rusticle.db-wal` and `rusticle.db-shm` if they exist. After a crash, these can hold changes that would damage the restored copy.
3. Rename the copy to `rusticle.db`.
4. Start the older version.

## Develop and test

You need Go 1.27.4 or later, Node 24 or later, [pnpm](https://pnpm.io/installation) 12, Git, curl and jq. The tests start the real service and download the pinned rustic into `bin/` on first use.

Build the UI first, because it is embedded in the Go program:

```sh
cd ui
pnpm install --frozen-lockfile
pnpm run build       # into internal/service/web/dist
pnpm run check       # types
pnpm run lint        # oxlint, where warnings fail too
pnpm run format      # oxfmt; CI runs format:check, which changes nothing
pnpm test            # browser tests, which need Google Chrome and build everything themselves
```

Then, from the top folder:

```sh
go test ./...        # service and script tests; a stand-in answers instead of AWS
scripts/test-terraform.sh  # Terraform, planned without an AWS account, and the example pipeline; needs Terraform
scripts/scan.sh      # secrets, account IDs, email addresses and personal paths in this branch's commits
scripts/check-s3.sh  # key checks, backup, maintenance, restore, the rollback drill and remote state over S3, against a local test server; CI splits its sections across parallel jobs
scripts/check-kit.sh  # makes a recovery kit and restores every storage class by following it, against the same server; about a minute
scripts/check-adoption.sh  # the guide to adopting an existing setup, followed on a sample one; about 5 minutes
```

`check-s3.sh` needs the built UI, Go, Python 3.11 or later, Terraform, the AWS CLI, jq and OpenSSL, but no AWS account. It applies the Terraform configuration to a local [S3 test server](docs/research/s3-test-server.md), which also lists what that server can't prove. It runs the commands printed in the [restore](docs/restore-without-rusticle.md) and [rollback](docs/guides/roll-back-tampered-storage.md) guides, so changing a guide changes the check. The restore guide is also the source of the recovery kit's steps, which `check-kit.sh` follows. `check-kit.sh` needs the same as `check-s3.sh`, except Terraform, jq and OpenSSL. `check-adoption.sh` needs the same as `check-s3.sh`, except the built UI, Go and OpenSSL. It runs the commands and files printed in the [adoption guide](docs/guides/adopt-existing-setup.md), so change the guide and the sample setup in `terraform/tests/existing-setup` together.

The container tests also need Docker, and take about a minute because they watch an idle container:

```sh
docker build -t rusticle .
RUSTICLE_IMAGE=rusticle go test -tags container -count=1 -v .
RUSTICLE_IMAGE=rusticle go test -tags container -count=1 -v -run TestContainer ./internal/service
```

They check health, setup, sign-in, capabilities, idle memory (under 50 MB) and that an idle service writes nothing to disk. The second command covers a full disk, a service that is killed, also while it has stopped containers, and stopping real containers through the socket proxy from the [guide](docs/guides/stop-containers.md).

To run the service without Docker, use the pinned rustic, because Rusticle depends on that version's output:

```sh
scripts/fetch-rustic.sh "$(go env GOOS)-$(go env GOARCH)" bin/rustic
go run . -listen localhost:8080 -config ./config -rustic bin/rustic
```

Add `-aws-endpoint http://localhost:5000` to use a test server such as moto instead of AWS.

To see UI changes as you make them, leave that running and start `pnpm run dev` in `ui/`. Every shared component is shown in its states at `/components.html`.

pnpm switches itself to the version and checksum pinned in `ui/package.json`. When you change that version, change the image in the `Dockerfile` too.

[ui/pnpm-workspace.yaml](ui/pnpm-workspace.yaml) guards against hijacked packages: a version must be a week old, must not lose proof of origin, and can't run install scripts unless listed. If an install is refused, pick an older version. Add an exception only for an urgent security fix, for that exact version.

rustic's version and checksums are set in [scripts/fetch-rustic.sh](scripts/fetch-rustic.sh). The service and container tests also assert the version, so update them when you change it. Then run `scripts/check-rustic.sh`, which checks the [rustic behavior the design depends on](docs/research/rustic-behavior.md). It needs jq, OpenSSL and 8 GB of free disk. Also run `scripts/measure-rustic-memory.sh` (hours, about 15 GB of free disk, Docker) and update the [memory limits](docs/research/rustic-memory.md), because rustic's memory use can change between versions.

## License

[Apache-2.0](LICENSE)

The image also contains rustic, Go and JavaScript packages, and fonts, which have their own licenses. Their license texts and notices are in the image's `/licenses` folder, and those of its Debian packages in `/usr/share/doc`. To copy them out while Rusticle runs:

```sh
docker compose cp rusticle:/licenses .
```

[scripts/licenses.sh](scripts/licenses.sh) collects them during each build, for the versions that the image contains. For rustic's Rust crates it covers every crate in rustic's lock file, which is more than the program uses. Some were published without a license file. `rustic/NO-LICENSE-FILE.txt` lists those with the license that they declare.
