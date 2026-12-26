# Remote state and a GitHub Actions pipeline

This is optional. Rusticle works with the state on your own computer, which is the default.

- **Remote state** keeps Terraform's state in an S3 bucket, so losing your computer doesn't lose it.
- **The pipeline** plans each pull request and applies what you approve. It signs in to AWS for up to an hour at a time, so GitHub stores no AWS key.

You can stop after remote state. The pipeline needs remote state.

You need [Terraform](https://developer.hashicorp.com/terraform/install) 1.10 or later and AWS admin credentials on your own computer. The pipeline also needs your own GitHub repository holding a copy of this one, and the [GitHub CLI](https://cli.github.com).

The files are in [terraform/pipeline](../../terraform/pipeline):

| File | What it is |
|---|---|
| `main.tf` | The state bucket, and the two roles GitHub uses |
| `examples/backend.tf` | Tells Terraform to use the state bucket |
| `examples/terraform-plan.yml` | Plans pull requests, and checks every week that AWS still matches `main` |
| `examples/terraform-apply.yml` | Plans what was merged, waits for approval, then applies that plan |

The examples do nothing until you copy them.

## Move the state to S3

Run everything from the `terraform/` folder with your admin credentials.

### 1. Create the bucket

```sh
export AWS_REGION=eu-north-1   # the region in your terraform.tfvars
echo "region = \"$AWS_REGION\"" > pipeline/terraform.tfvars
terraform -chdir=pipeline init
terraform -chdir=pipeline apply
```

The bucket is versioned, encrypted, private and HTTPS-only. Its own small state stays on your computer, in `terraform/pipeline/`, because a bucket can't hold the state that creates it. Keep that file.

### 2. Move the state

First make sure nobody else is running Terraform and that nothing is waiting to change:

```sh
terraform plan                 # must say "No changes"
cp terraform.tfstate ../../rusticle-before-move.tfstate   # a copy outside the repository
```

Then copy the example and move the state. Answer `yes` when Terraform asks whether to copy it.

```sh
cp pipeline/examples/backend.tf .
state_bucket=$(terraform -chdir=pipeline output -raw state_bucket)
terraform init -migrate-state -backend-config="bucket=$state_bucket" -backend-config="region=$AWS_REGION"
terraform plan                 # must say "No changes" again
```

**If the second plan wants to create anything, stop and don't apply.** Terraform isn't reading the state you had. Go back as described below.

When the plan is clean, delete `terraform.tfstate` and `terraform.tfstate.backup` from `terraform/`, and later your copy. They hold your account ID and email address.

On another computer, run the same `terraform init` without `-migrate-state`. The bucket is named `pipeline-rusticle-<account ID>-state`.

### Locks

Terraform locks the state by writing `rusticle.tfstate.tflock` next to it, and removes it at the end. If a run was killed and its lock remains, check that nothing is still running, then use the ID from the error message:

```sh
terraform force-unlock <lock ID>
```

### Go back to local state

```sh
rm backend.tf
terraform init -migrate-state
terraform plan                 # must say "No changes"
```

To undo a damaged state instead, bring back an earlier version of `rusticle.tfstate` in the bucket with admin credentials.

## Set up the pipeline

### 1. Check that your repository can protect it

The apply role trusts one GitHub environment, named `aws`. That is only as safe as the environment's rules, and GitHub limits those by plan ([GitHub's documentation](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments)):

| Your repository | What protects applying |
|---|---|
| Public, any plan | Approval by a reviewer |
| Private, GitHub Enterprise | Approval by a reviewer |
| Private, GitHub Pro or Team | No approval step. Only `main` can apply, so merging is the approval: protect `main` |
| Private, GitHub Free | Nothing. Anyone who can push could apply anything. **Don't set up the pipeline**; use remote state alone |

In a public repository, everyone can read the logs, including the plans. The workflows keep your account ID and alert email in secrets, which GitHub hides in logs, and encrypt the saved plan. Other settings, such as your budget, are visible.

### 2. Protect the environment

Do this before creating the roles. In your repository on GitHub:

1. Open Settings, then Environments, and create `aws`.
2. Under deployment branches, choose selected branches and add only `main`. Without this, any branch can ask to apply.
3. Add yourself as a required reviewer, if your plan offers it, and turn off the option that lets administrators bypass the rules.
4. Under Settings, then Rules, require a pull request before anything reaches `main`.

### 3. Create the roles

AWS must know the exact name GitHub signs in with. Repositories created, renamed or transferred after July 15, 2026 use a form with ID numbers, so look it up instead of guessing:

```sh
repo=<owner>/<name>
prefix=$(gh api "repos/$repo/actions/oidc/customization/sub" --jq .sub_claim_prefix)
echo "$prefix"                 # such as repo:owner@123/name@456
```

If it prints nothing or `null`, use `prefix="repo:$repo"`. Then, from `terraform/`:

```sh
echo "github_subject_prefix = \"$prefix\"" >> pipeline/terraform.tfvars
terraform -chdir=pipeline apply
```

- If AWS says the identity provider already exists, add `create_github_provider = false` to `pipeline/terraform.tfvars`. An account can have only one for GitHub.
- If you set `bucket_names` for Rusticle, list those names there too: `extra_bucket_names = ["existing-hot", "existing-cold"]`.
- The roles only cover users whose names start with `rusticle-`. If you set `user_names` to other names, for example because you adopted an existing setup, first add each one to `users` in `pipeline/main.tf`, in the same form as the entry there. Otherwise AWS refuses the plan.

| Role | Who can use it | What it can do |
|---|---|---|
| `pipeline-rusticle-plan` | Pull requests, and `main` | Read the state and the settings of Rusticle's resources, and write the lock file. It is refused all backup data. |
| `pipeline-rusticle-apply` | Jobs in the `aws` environment | Also change resources whose names start with `rusticle-`. It is refused backup data, bypassing the lock, creating AWS keys, changing the pipeline's roles and attaching other policies. |

The apply role can't delete buckets or users. Do that with your admin credentials. It can edit the policies of the backup and restore keys, because managing them is its job, so read the plan before you approve it.

### 4. Tell GitHub your settings

```sh
gh variable set AWS_REGION --repo "$repo" --body "$AWS_REGION"
gh secret set AWS_ACCOUNT_ID --repo "$repo" --body "$(aws sts get-caller-identity --query Account --output text)"
gh secret set ALERT_EMAIL --repo "$repo"          # asks for the address
openssl rand -base64 32 | gh secret set PLAN_PASSPHRASE --repo "$repo"
```

None of these is an AWS key. Account ID and email are secrets only so that GitHub hides them in logs.

Git ignores your `terraform.tfvars`, so the pipeline can't see it. **If it holds anything besides `region` and `alert_email`, move those lines** to `terraform/pipeline.auto.tfvars`, or the pipeline would set them back to their defaults. That would turn the missed-backup alarm off again, for example.

```hcl
missed_backup_alarm_enabled = true
monthly_budget_usd          = 20
```

Git ignores this file too until you add it with `git add -f terraform/pipeline.auto.tfvars`. Never put your email address or account ID in it.

### 5. Add the workflows

From the top folder, on a new branch:

```sh
mkdir -p .github/workflows
cp terraform/pipeline/examples/terraform-*.yml .github/workflows/
git add terraform/backend.tf .github/workflows
```

Commit, push and open a pull request. Its plan must say "No changes". After you merge it, the apply workflow plans again and stops there, because there is nothing to apply.

From then on:

1. A pull request that touches `terraform/` shows its plan in the "Terraform plan" run. Pull requests from forks are skipped, because GitHub gives them no AWS access.
2. After merging, "Terraform apply" plans again and waits. Read that plan, then approve it. Exactly that plan is applied. If the state has changed since, Terraform refuses it: run the workflow again. A later merge waits until you approve or reject the earlier one.
3. Every Monday the plan workflow compares AWS with `main`, and fails if they differ. Merged changes that nobody applied count too. GitHub stops scheduled runs in a public repository after 60 days without activity.

After a change to the keys' policies, run `scripts/simulate-policies.sh` from your own computer to prove their limits still hold. The pipeline doesn't.

Update pinned actions by changing the commit and the version comment together. Don't use an older Terraform on your computer than the version in the workflows.

## When it doesn't work

| Message | Cause |
|---|---|
| `Not authorized to perform sts:AssumeRoleWithWebIdentity` | GitHub's name for the job doesn't match the role. Look up the prefix again (step 3) and compare it with the role's trust policy: `aws iam get-role --role-name pipeline-rusticle-plan --query Role.AssumeRolePolicyDocument`. The apply job must run in the environment `aws`, and the plan job in none. |
| `Error acquiring the state lock` | Another run is using the state, or one was killed. See [Locks](#locks). |
| `AccessDenied` naming `s3:GetObject` on a backup file | Working as intended: no role may read backup data. |
| `AccessDenied` while applying | The change needs something the apply role leaves out, such as deleting a bucket. Apply it with your admin credentials. |
| `Saved plan is stale` | The state changed after the plan was made. Run the workflow again. |
