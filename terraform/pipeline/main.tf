# Optional: a bucket for remote state, and the roles a GitHub Actions pipeline
# uses. Nothing here is needed to use Rusticle.
# docs/guides/remote-state-and-pipeline.md explains how to set it up.
terraform {
  required_version = ">= 1.10" # the first version that can lock state in S3
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "region" {
  description = "AWS region, the same one as for Rusticle's buckets. There is no default."
  type        = string
  nullable    = false
}

variable "github_subject_prefix" {
  description = "How GitHub names your repository when it signs in to AWS, such as repo:owner@123/name@456. Leave it out to create only the state bucket."
  type        = string
  default     = null
  validation {
    condition     = var.github_subject_prefix == null || can(regex("^repo:[^*?:/]+/[^*?:/]+$", var.github_subject_prefix))
    error_message = "github_subject_prefix must name one repository, such as repo:owner@123/name@456, without wildcards."
  }
}

variable "create_github_provider" {
  description = "Whether to create the AWS account's identity provider for GitHub. An account can have only one, so turn this off if it already exists."
  type        = bool
  default     = true
  nullable    = false
}

variable "extra_bucket_names" {
  description = "Every bucket name set in bucket_names in Rusticle's configuration, if any."
  type        = list(string)
  default     = []
  nullable    = false
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { Project = "rusticle" }
  }
}

data "aws_caller_identity" "current" {}

locals {
  account = data.aws_caller_identity.current.account_id
  github  = "token.actions.githubusercontent.com"

  # What the pipeline manages starts with "rusticle-". The pipeline's own names
  # start with "pipeline-rusticle-", so no rule for the first matches the second.
  buckets  = concat(["arn:aws:s3:::rusticle-*"], [for b in var.extra_bucket_names : "arn:aws:s3:::${b}"])
  topics   = ["arn:aws:sns:${var.region}:${local.account}:rusticle-*"]
  alarms   = ["arn:aws:cloudwatch:${var.region}:${local.account}:alarm:rusticle-*"]
  budgets  = ["arn:aws:budgets::${local.account}:budget/rusticle-*"]
  users    = ["arn:aws:iam::${local.account}:user/rusticle-*"]
  policies = ["arn:aws:iam::${local.account}:policy/rusticle-*"]

  state_bucket = "arn:aws:s3:::${aws_s3_bucket.state.bucket}"
  state        = "${local.state_bucket}/rusticle.tfstate"
  lock         = "${local.state}.tflock"
}

### Remote state

resource "aws_s3_bucket" "state" {
  bucket = "pipeline-rusticle-${local.account}-state"
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.state.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "state" {
  bucket = aws_s3_bucket.state.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_public_access_block" "state" {
  bucket                  = aws_s3_bucket.state.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_policy" "state" {
  bucket = aws_s3_bucket.state.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "HTTPSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = [local.state_bucket, "${local.state_bucket}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.state]
}

output "state_bucket" {
  description = "Bucket that holds the remote state."
  value       = aws_s3_bucket.state.bucket
}

### GitHub Actions

resource "aws_iam_openid_connect_provider" "github" {
  count          = var.github_subject_prefix != null && var.create_github_provider ? 1 : 0
  url            = "https://${local.github}"
  client_id_list = ["sts.amazonaws.com"]
}

locals {
  subjects = {
    # Includes main for the weekly drift check and for the plan that is approved.
    plan = ["pull_request", "ref:refs/heads/main"]
    # GitHub issues this subject only to jobs that passed the environment's rules.
    apply = ["environment:aws"]
  }

  read = [
    {
      Sid      = "ReadBucketSettings"
      Effect   = "Allow"
      Action   = ["s3:GetBucket*", "s3:GetAccelerateConfiguration", "s3:GetEncryptionConfiguration", "s3:GetLifecycleConfiguration", "s3:GetReplicationConfiguration", "s3:ListBucket", "s3:ListTagsForResource"]
      Resource = local.buckets
    },
    {
      Sid      = "ReadTopics"
      Effect   = "Allow"
      Action   = ["sns:GetTopicAttributes", "sns:GetSubscriptionAttributes", "sns:ListTagsForResource"]
      Resource = local.topics
    },
    {
      # As for the backup key. Alarm settings aren't sensitive.
      Sid      = "ReadAlarms"
      Effect   = "Allow"
      Action   = ["cloudwatch:DescribeAlarms"]
      Resource = ["*"]
    },
    {
      Sid      = "ReadAlarmTags"
      Effect   = "Allow"
      Action   = ["cloudwatch:ListTagsForResource"]
      Resource = local.alarms
    },
    {
      Sid      = "ReadBudget"
      Effect   = "Allow"
      Action   = ["budgets:ViewBudget", "budgets:ListTagsForResource"]
      Resource = local.budgets
    },
    {
      Sid      = "ReadIdentities"
      Effect   = "Allow"
      Action   = ["iam:GetUser", "iam:ListUserTags", "iam:ListAttachedUserPolicies", "iam:GetPolicy", "iam:GetPolicyVersion", "iam:ListPolicyVersions", "iam:ListPolicyTags"]
      Resource = concat(local.users, local.policies)
    },
    {
      Sid      = "ListState"
      Effect   = "Allow"
      Action   = ["s3:ListBucket"]
      Resource = [local.state_bucket]
    },
    {
      Sid      = "ReadState"
      Effect   = "Allow"
      Action   = ["s3:GetObject"]
      Resource = [local.state, local.lock]
    },
  ]

  permissions = {
    plan = [
      {
        # Even a plan locks the state.
        Sid      = "Lock"
        Effect   = "Allow"
        Action   = ["s3:PutObject", "s3:DeleteObject"]
        Resource = [local.lock]
      },
      {
        # Holds even if someone later attaches ReadOnlyAccess.
        Sid         = "DenyBackupData"
        Effect      = "Deny"
        Action      = ["s3:GetObject*", "s3:RestoreObject"]
        NotResource = [local.state, local.lock]
      },
    ]
    # Leaves out deleting buckets and users: do that with admin credentials.
    apply = [
      {
        Sid      = "WriteState"
        Effect   = "Allow"
        Action   = ["s3:PutObject"]
        Resource = [local.state, local.lock]
      },
      {
        Sid      = "Unlock"
        Effect   = "Allow"
        Action   = ["s3:DeleteObject"]
        Resource = [local.lock]
      },
      {
        Sid    = "ChangeBuckets"
        Effect = "Allow"
        Action = [
          "s3:CreateBucket",
          "s3:DeleteBucketPolicy",
          "s3:PutBucketNotification",
          "s3:PutBucketObjectLockConfiguration",
          "s3:PutBucketPolicy",
          "s3:PutBucketPublicAccessBlock",
          "s3:PutBucketTagging",
          "s3:PutBucketVersioning",
          "s3:PutEncryptionConfiguration",
          "s3:PutLifecycleConfiguration",
          "s3:TagResource",
          "s3:UntagResource",
        ]
        Resource = local.buckets
      },
      {
        Sid      = "ChangeTopics"
        Effect   = "Allow"
        Action   = ["sns:CreateTopic", "sns:DeleteTopic", "sns:SetTopicAttributes", "sns:Subscribe", "sns:Unsubscribe", "sns:SetSubscriptionAttributes", "sns:TagResource", "sns:UntagResource"]
        Resource = local.topics
      },
      {
        Sid      = "ChangeAlarms"
        Effect   = "Allow"
        Action   = ["cloudwatch:PutMetricAlarm", "cloudwatch:DeleteAlarms", "cloudwatch:TagResource", "cloudwatch:UntagResource"]
        Resource = local.alarms
      },
      {
        Sid      = "ChangeBudget"
        Effect   = "Allow"
        Action   = ["budgets:ModifyBudget", "budgets:TagResource", "budgets:UntagResource"]
        Resource = local.budgets
      },
      {
        Sid    = "ChangeIdentities"
        Effect = "Allow"
        Action = [
          "iam:CreateUser",
          "iam:TagUser",
          "iam:UntagUser",
          "iam:AttachUserPolicy",
          "iam:DetachUserPolicy",
          "iam:CreatePolicy",
          "iam:DeletePolicy",
          "iam:CreatePolicyVersion",
          "iam:DeletePolicyVersion",
          "iam:TagPolicy",
          "iam:UntagPolicy",
        ]
        Resource = concat(local.users, local.policies)
      },
      {
        Sid         = "DenyBackupData"
        Effect      = "Deny"
        Action      = ["s3:GetObject*", "s3:PutObject*", "s3:DeleteObject*", "s3:RestoreObject", "s3:BypassGovernanceRetention"]
        NotResource = [local.state, local.lock]
      },
      {
        Sid      = "DenyKeys"
        Effect   = "Deny"
        Action   = ["iam:CreateAccessKey", "iam:CreateLoginProfile", "iam:UpdateLoginProfile"]
        Resource = ["*"]
      },
      {
        Sid      = "DenyPipelineChanges"
        Effect   = "Deny"
        Action   = ["iam:*"]
        Resource = ["arn:aws:iam::${local.account}:role/pipeline-rusticle-*", "arn:aws:iam::${local.account}:oidc-provider/*"]
      },
      {
        Sid       = "DenyUnrelatedPolicies"
        Effect    = "Deny"
        Action    = ["iam:AttachUserPolicy", "iam:AttachGroupPolicy", "iam:AttachRolePolicy"]
        Resource  = ["*"]
        Condition = { ArnNotLike = { "iam:PolicyARN" = one(local.policies) } }
      },
    ]
  }
}

resource "aws_iam_role" "pipeline" {
  for_each = var.github_subject_prefix == null ? {} : local.subjects
  name     = "pipeline-rusticle-${each.key}"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = "arn:aws:iam::${local.account}:oidc-provider/${local.github}" }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = { StringEquals = {
        "${local.github}:aud" = "sts.amazonaws.com"
        "${local.github}:sub" = [for s in each.value : "${var.github_subject_prefix}:${s}"]
      } }
    }]
  })
  # AWS refuses a role that trusts a provider that doesn't exist yet.
  depends_on = [aws_iam_openid_connect_provider.github]
}

resource "aws_iam_role_policy" "pipeline" {
  for_each = aws_iam_role.pipeline
  name     = "pipeline"
  role     = each.value.name
  policy   = jsonencode({ Version = "2012-10-17", Statement = concat(local.read, local.permissions[each.key]) })
}
