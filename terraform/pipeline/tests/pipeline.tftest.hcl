# Plans the pipeline's own resources against a stand-in AWS provider, and
# checks that the example workflows match them.
mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
}

variables {
  region                = "eu-north-1"
  github_subject_prefix = "repo:example@123456/rusticle@456789"
}

run "state_bucket_is_versioned_encrypted_private_and_https_only" {
  command = plan

  assert {
    condition     = aws_s3_bucket_versioning.state.versioning_configuration[0].status == "Enabled"
    error_message = "The state bucket must be versioned."
  }
  assert {
    condition     = one(one(aws_s3_bucket_server_side_encryption_configuration.state.rule).apply_server_side_encryption_by_default).sse_algorithm == "AES256"
    error_message = "The state bucket must be encrypted."
  }
  assert {
    condition = alltrue([for k in ["block_public_acls", "block_public_policy", "ignore_public_acls", "restrict_public_buckets"] :
    aws_s3_bucket_public_access_block.state[k]])
    error_message = "The state bucket must block all public access."
  }
  assert {
    condition = jsondecode(aws_s3_bucket_policy.state.policy).Statement == [{
      Sid       = "HTTPSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::pipeline-rusticle-123456789012-state", "arn:aws:s3:::pipeline-rusticle-123456789012-state/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
    error_message = "The state bucket must refuse requests that don't use HTTPS."
  }
}

run "remote_state_alone_trusts_nobody" {
  command = plan
  variables {
    github_subject_prefix = null
  }

  assert {
    condition     = length(aws_iam_role.pipeline) == 0 && length(aws_iam_openid_connect_provider.github) == 0
    error_message = "Without a GitHub repository there must be no roles for GitHub to use."
  }
}

run "only_this_repository_can_use_the_roles" {
  command = plan

  assert {
    condition = { for k, r in aws_iam_role.pipeline : k => jsondecode(r.assume_role_policy).Statement } == {
      for k, subjects in {
        plan  = ["repo:example@123456/rusticle@456789:pull_request", "repo:example@123456/rusticle@456789:ref:refs/heads/main"]
        apply = ["repo:example@123456/rusticle@456789:environment:aws"]
        } : k => [{
          Effect    = "Allow"
          Principal = { Federated = "arn:aws:iam::123456789012:oidc-provider/token.actions.githubusercontent.com" }
          Action    = "sts:AssumeRoleWithWebIdentity"
          Condition = { StringEquals = {
            "token.actions.githubusercontent.com:aud" = "sts.amazonaws.com"
            "token.actions.githubusercontent.com:sub" = subjects
          } }
      }]
    }
    error_message = "Pull requests and main may plan; only the protected environment may apply."
  }
}

run "plan_role_writes_only_the_lock_file_and_never_reads_backups" {
  command = plan

  assert {
    condition = [for s in jsondecode(aws_iam_role_policy.pipeline["plan"].policy).Statement : { action = s.Action, resource = s.Resource }
      if s.Effect == "Allow" && anytrue([for a in s.Action : !can(regex(":(Get|List|Describe|View)", a))])] == [{
        action   = ["s3:PutObject", "s3:DeleteObject"]
        resource = ["arn:aws:s3:::pipeline-rusticle-123456789012-state/rusticle.tfstate.tflock"]
    }]
    error_message = "The plan role may write nothing but the lock file."
  }
  assert {
    condition = [for s in jsondecode(aws_iam_role_policy.pipeline["plan"].policy).Statement : { action = s.Action, except = s.NotResource } if s.Effect == "Deny"] == [{
      action = ["s3:GetObject*", "s3:RestoreObject"]
      except = ["arn:aws:s3:::pipeline-rusticle-123456789012-state/rusticle.tfstate", "arn:aws:s3:::pipeline-rusticle-123456789012-state/rusticle.tfstate.tflock"]
    }]
    error_message = "The plan role must be refused reading any object but the state and its lock."
  }
}

run "apply_role_cannot_raise_its_own_rights_or_touch_backups" {
  command = plan

  assert {
    condition = alltrue(flatten([for s in jsondecode(aws_iam_role_policy.pipeline["apply"].policy).Statement :
      [for r in s.Resource : !strcontains(r, "pipeline-rusticle") || startswith(r, "arn:aws:s3:::pipeline-rusticle-123456789012-state")]
      if s.Effect == "Allow"
    ]))
    error_message = "The apply role may use nothing of the pipeline's but the state bucket."
  }
  assert {
    condition = alltrue(flatten([for s in jsondecode(aws_iam_role_policy.pipeline["apply"].policy).Statement :
      [for r in s.Resource : r != "*" && !strcontains(r, ":role/")]
      if s.Effect == "Allow" && s.Sid != "ReadAlarms"
    ]))
    error_message = "The apply role's writes must name Rusticle's resources, and no role."
  }
  assert {
    condition = { for s in jsondecode(aws_iam_role_policy.pipeline["apply"].policy).Statement : s.Sid => s if s.Effect == "Deny" } == {
      DenyBackupData = {
        Sid         = "DenyBackupData"
        Effect      = "Deny"
        Action      = ["s3:GetObject*", "s3:PutObject*", "s3:DeleteObject*", "s3:RestoreObject", "s3:BypassGovernanceRetention"]
        NotResource = ["arn:aws:s3:::pipeline-rusticle-123456789012-state/rusticle.tfstate", "arn:aws:s3:::pipeline-rusticle-123456789012-state/rusticle.tfstate.tflock"]
      }
      DenyKeys = {
        Sid      = "DenyKeys"
        Effect   = "Deny"
        Action   = ["iam:CreateAccessKey", "iam:CreateLoginProfile", "iam:UpdateLoginProfile"]
        Resource = ["*"]
      }
      DenyPipelineChanges = {
        Sid      = "DenyPipelineChanges"
        Effect   = "Deny"
        Action   = ["iam:*"]
        Resource = ["arn:aws:iam::123456789012:role/pipeline-rusticle-*", "arn:aws:iam::123456789012:oidc-provider/*"]
      }
      DenyUnrelatedPolicies = {
        Sid       = "DenyUnrelatedPolicies"
        Effect    = "Deny"
        Action    = ["iam:AttachUserPolicy", "iam:AttachGroupPolicy", "iam:AttachRolePolicy"]
        Resource  = ["*"]
        Condition = { ArnNotLike = { "iam:PolicyARN" = "arn:aws:iam::123456789012:policy/rusticle-*" } }
      }
    }
    error_message = "The apply role must be refused backup data, unlocking, keys, its own role and unrelated policies."
  }
}

run "buckets_with_other_names_can_be_managed" {
  command = plan
  variables {
    extra_bucket_names = ["existing-cold"]
  }

  assert {
    condition = alltrue([for role in ["plan", "apply"] : anytrue([for s in jsondecode(aws_iam_role_policy.pipeline[role].policy).Statement :
    s.Sid == "ReadBucketSettings" && contains(try(s.Resource, []), "arn:aws:s3:::existing-cold")])])
    error_message = "Both roles need the overridden bucket names."
  }
}

run "example_workflows_match_the_roles_and_store_no_keys" {
  command = plan

  assert {
    condition = (yamldecode(file("examples/terraform-plan.yml")).jobs.plan.env.ROLE == "arn:aws:iam::$${{ secrets.AWS_ACCOUNT_ID }}:role/${aws_iam_role.pipeline["plan"].name}"
      && yamldecode(file("examples/terraform-apply.yml")).jobs.plan.env.ROLE == "arn:aws:iam::$${{ secrets.AWS_ACCOUNT_ID }}:role/${aws_iam_role.pipeline["plan"].name}"
    && yamldecode(file("examples/terraform-apply.yml")).jobs.apply.env.ROLE == "arn:aws:iam::$${{ secrets.AWS_ACCOUNT_ID }}:role/${aws_iam_role.pipeline["apply"].name}")
    error_message = "Each job must use the role made for it."
  }
  assert {
    condition     = strcontains(aws_iam_role.pipeline["apply"].assume_role_policy, ":environment:${yamldecode(file("examples/terraform-apply.yml")).jobs.apply.environment}\"")
    error_message = "The apply job must run in the environment that the apply role trusts."
  }
  assert {
    condition = alltrue([for f in ["plan", "apply"] : strcontains(file("examples/terraform-${f}.yml"),
    replace(aws_s3_bucket.state.bucket, "123456789012", "$${{ secrets.AWS_ACCOUNT_ID }}"))])
    error_message = "The workflows must use the state bucket."
  }
  assert {
    condition     = alltrue([for f in keys(aws_iam_role.pipeline) : !can(regex("(?i)access.key", file("examples/terraform-${f}.yml")))])
    error_message = "The workflows must not use stored AWS keys."
  }
}
