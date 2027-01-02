# Install Rusticle and make a first backup

This guide goes from nothing to a first backup: storage on AWS, the container on your NAS, setup in the browser, and the alarm that tells you if backups ever stop. On the NAS, you edit only the Compose file or the Unraid template.

> [!WARNING]
> **Rusticle is a beta, so keep another copy of your data.** It stays one until a large restore from Deep Archive has succeeded on real AWS. This version can't restore from its own pages. You get files back with plain rustic, by following the recovery kit.

**Which NAS?** Unraid is the system that Rusticle is made for. The template hasn't been tried on a real Unraid system yet, so please [report](https://github.com/rioam2/rusticle-s3-glacier-backup/issues) what doesn't work. Any other NAS that runs Docker Compose is supported as best effort.

## What you need

- A NAS with an amd64 or arm64 processor and 2 GB of memory to spare, running Unraid or Docker Compose. [Large backups need more](#memory-for-large-backups).
- An AWS account. Protect its login with multi-factor authentication, and don't keep it only on the NAS.
- On your own computer, not the NAS: [Git](https://git-scm.com/downloads), [Terraform](https://developer.hashicorp.com/terraform/install) 1.7 or later, and the [AWS CLI](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html), [signed in](https://docs.aws.amazon.com/cli/latest/userguide/cli-chap-authentication.html) as an admin of that account. `aws sts get-caller-identity` shows who you are.

If you already back up with rustic to buckets that Terraform created, don't follow step 1. Read [Adopt an existing setup](adopt-existing-setup.md) first.

## 1. Create the storage on AWS

**Before you start: this is slow to undo, on purpose.** AWS locks what you back up for 90 days, or 180 in Deep Archive, so that a thief can't delete it. You pay for it that long even if you change your mind, and Terraform refuses to destroy the buckets. Empty buckets cost nothing, so try Rusticle with a small folder first.

1. On your computer, get Rusticle's files:

   ```sh
   git clone https://github.com/rioam2/rusticle-s3-glacier-backup.git
   cd rusticle-s3-glacier-backup/terraform
   ```

   Then switch to the newest [release](https://github.com/rioam2/rusticle-s3-glacier-backup/releases), so that the files fit the image, such as with `git checkout v0.1.0-beta.1`.

2. Create the file `terraform.tfvars` in that folder, with your own region and address:

   ```hcl
   region      = "eu-north-1"         # choose your region; there is no default
   alert_email = "you@example.com"    # where AWS sends alerts and budget warnings
   ```

3. Create the storage. Terraform shows what it will create, and asks before it does:

   ```sh
   terraform init
   terraform apply
   ```

   Keep this folder. It holds Terraform's state, which you need for every later change.

4. **Confirm the email from AWS.** Its subject is "AWS Notification - Subscription Confirmation". Check the spam folder too. Until you click the link, no alert arrives.
5. **Activate the `Project` tag**, or the budget never warns you. In the AWS console, open Billing and Cost Management, then Cost allocation tags. The tag can take a day to appear there, so put it in your calendar.

[Create the storage on AWS](../../README.md#create-the-storage-on-aws) explains what was created and what you can change.

## 2. Start Rusticle on the NAS

**Never expose Rusticle to the internet.** Don't forward its port on your router. To reach it from outside, use a VPN.

**HTTPS is recommended**, because over plain HTTP others on your network can read what you type, including the backup key and the admin password. Rusticle has no HTTPS of its own, so put it behind a [reverse proxy](../../README.md#reverse-proxy) that has a certificate, before you type anything into it. Without one, go on only if you trust everyone on your network.

### With Docker Compose

1. Make a folder for Rusticle on the NAS and copy [compose.yaml](../../compose.yaml) into it.
2. Edit the copy. Its comments explain every setting:
   - **Folders to back up:** mount each one under `/source`, read-only, such as `/mnt/user/photos:/source/photos:ro`.
   - **Time zone:** replace `UTC` with yours, such as `Europe/Berlin`. Backups run at the times of this zone.
   - **Config folder:** Docker manages it, unless you enter a folder of your own.
3. In that folder, start it:

   ```sh
   docker compose up -d --wait
   ```

4. Print the log, which has the one-time code for the next step:

   ```sh
   docker compose logs rusticle
   ```

### On Unraid

1. In the Apps tab, search for Rusticle. If it isn't listed there yet, fetch the template in Unraid's terminal, then open the Docker tab, choose Add Container and select `rusticle` as the template:

   ```sh
   wget -P /boot/config/plugins/dockerMan/templates-user https://raw.githubusercontent.com/rioam2/rusticle-s3-glacier-backup/main/templates/rusticle.xml
   ```

2. Fill in the template:
   - **Config folder:** keep `/mnt/user/appdata/rusticle`. Never use the flash drive (`/boot`). It ignores file permissions, so others may be able to read the encryption key.
   - **Folders to back up:** "Photos" is an example, which you can leave empty. Add a path for every other folder, with a container path of its own such as `/source/documents`, and the access mode Read Only.
   - **Restore folder:** leave it empty. This version doesn't use it.
   - The time zone is the one from Unraid's own settings.
3. Apply it, then turn on Autostart for the container in the Docker tab.
4. Open the container's menu and choose Logs, which have the one-time code for the next step.

If you later let plans [stop containers](stop-containers.md), also raise Docker Stop Timeout under Settings, Docker to 120 seconds. Unraid uses its own limit, 10 seconds by default, and not the one from the template. After that, Docker would kill Rusticle before it has started your containers again.

## 3. Set it up in the browser

Open `http://<address of your NAS>:8080`, or the address of your reverse proxy.

1. **Enter the one-time code** from the log. It proves that you control the container. It changes with each start until setup has a password.
2. **Choose the admin password**, which you sign in with.
3. **Connect to AWS.** On your computer, in the `terraform` folder, print the settings block and the commands for keys:

   ```sh
   terraform output -raw settings_block
   terraform output -raw key_commands
   ```

   Paste the whole settings block. Then run the first of the printed commands, which creates the backup key, and enter its `AccessKeyId` and `SecretAccessKey`. AWS shows the secret key only once. Never enter an admin key here. A new key can take a few seconds to work, so test again if the first test fails.
4. **Save the recovery kit** somewhere other than the NAS. Without the repository password in it, nobody can recover your data: not you, not Rusticle, not AWS. Keep your [AWS login](../../README.md#the-recovery-kit) apart from the NAS too.

## 4. Make the first backup

1. Choose Create a plan. Start with a small folder, because a first upload can take days and other plans wait behind it.
2. Choose its folders, a schedule and a storage class. The form compares the classes' cost and restore time. For now, all plans use the class of the first one.
3. Choose **Create plan and run it now**, and wait until the overview shows that the backup succeeded.
4. Under Settings, Connection to AWS, test the connection again. Only now can Rusticle check that the backup key can't read archived data.
5. Under Settings, Alerts, send a test alert, and check that the email arrives.

## 5. Turn on the missed-backup alarm

AWS can email you when no backup has arrived for 48 hours, even if the NAS is dead. The alarm starts off, because it would fire before the first backup. **Do this only after a backup has succeeded.**

1. On your computer, add this line to `terraform.tfvars`:

   ```hcl
   missed_backup_alarm_enabled = true
   ```

2. Run `terraform apply` again.
3. On Rusticle's overview, choose Refresh from AWS. It warns as long as the alarm is off or the email address isn't confirmed.

Keep at least one plan on a nightly schedule, or the alarm fires when nothing is wrong. That's it: Rusticle now backs up on its own, and you hear about it when it can't.

## Memory for large backups

The limit of 2 GB is enough for up to about 1 TB in one storage class. About 3 TB need 3 GB, and about 10 TB need 6 GB. These are [estimates from measurements](../research/rustic-memory.md). Raise `mem_limit` in the Compose file, or `--memory` in the template's Extra Parameters, which the Advanced View shows. If memory runs out, the backup fails and says so.

## Update Rusticle

Read the notes of the new [release](https://github.com/rioam2/rusticle-s3-glacier-backup/releases) and [Upgrades](../../README.md#upgrades) first. With Compose, run this in the folder with your Compose file:

```sh
docker compose pull
docker compose up -d --wait
```

On Unraid, check for updates in the Docker tab and apply the update.

The tag `beta` always means the newest beta. To stay on one version, use its own tag, such as `ghcr.io/rioam2/rusticle:0.1.0-beta.1`. There is no `latest` tag, because no version is stable yet.

## Troubleshooting

**AWS refuses to let me read a file in a `-cold` bucket.** That is expected. With the backup key, every download of archived data ends with `AccessDenied`. So a thief who has the key can't read your archived data, and neither can Rusticle. To restore, create a restore key by following the recovery kit, and delete it afterwards.

**No email from AWS arrives.** Look for "AWS Notification - Subscription Confirmation" in the spam folder and click its link. If it is gone or no longer works, get a new one from the `terraform` folder:

```sh
terraform apply -replace=aws_sns_topic_subscription.alert_email
```

If the address is wrong, correct `alert_email` in `terraform.tfvars`, and apply and confirm again. Then send a test alert under Settings, Alerts.

**A backup is queued and doesn't start.** Backups run one at a time, and the plan's page names the one it waits for. It starts by itself. A first upload can take days, so run small plans first, or cancel the large one: what it has uploaded is used by its next backup, except for about the last 5 minutes. Plans that stop containers [skip to their next time](stop-containers.md#what-to-expect) after 5 minutes instead.

**My folder isn't in the plan form.** It must be mounted directly under `/source`, such as at `/source/photos`. After a change to the Compose file, run `docker compose up -d` again, because `restart` ignores the change.

**The image can't be pulled, or there is no release yet.** [Build it yourself](../../README.md#run-it).

**The page doesn't open.** Check in the log that Rusticle is listening. If another program uses port 8080, change the first 8080 in the Compose file or the port in the Unraid template. Inside the container, it stays 8080.
