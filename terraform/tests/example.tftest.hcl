# Plans the example configuration against a stand-in AWS provider, so no account is needed.
mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
}

variables {
  region = "eu-north-1"
}

run "creates_a_repository_for_each_storage_class" {
  command = plan

  assert {
    condition = output.repositories == {
      GLACIER_IR   = { hot = "rusticle-123456789012-glacier-ir-hot", cold = "rusticle-123456789012-glacier-ir-cold" }
      GLACIER      = { hot = "rusticle-123456789012-glacier-hot", cold = "rusticle-123456789012-glacier-cold" }
      DEEP_ARCHIVE = { hot = "rusticle-123456789012-deep-archive-hot", cold = "rusticle-123456789012-deep-archive-cold" }
    }
    error_message = "Each storage class needs its own hot and cold bucket, named with the account ID."
  }
}

run "names_can_be_overridden" {
  command = plan
  variables {
    bucket_names = { GLACIER = { hot = "existing-hot", cold = "existing-cold" } }
  }

  assert {
    condition     = output.repositories.GLACIER == { hot = "existing-hot", cold = "existing-cold" }
    error_message = "An existing repository's bucket names must be usable."
  }
  assert {
    condition     = output.repositories.DEEP_ARCHIVE.cold == "rusticle-123456789012-deep-archive-cold"
    error_message = "Classes without an override keep generated names."
  }
}

run "prints_a_settings_block_without_secrets" {
  command = plan

  assert {
    condition = jsondecode(output.settings_block) == {
      version = 1
      region  = "eu-north-1"
      repositories = [
        { class = "GLACIER_IR", hot = "rusticle-123456789012-glacier-ir-hot", cold = "rusticle-123456789012-glacier-ir-cold" },
        { class = "GLACIER", hot = "rusticle-123456789012-glacier-hot", cold = "rusticle-123456789012-glacier-cold" },
        { class = "DEEP_ARCHIVE", hot = "rusticle-123456789012-deep-archive-hot", cold = "rusticle-123456789012-deep-archive-cold" },
      ]
      settings_bucket = "rusticle-123456789012-settings"
    }
    error_message = "The settings block must be versioned JSON naming the region, every repository and the settings bucket, and nothing else."
  }
}

run "settings_bucket_is_versioned_private_https_only_and_unlocked" {
  command = plan
  variables {
    recovery_window_days = 30
  }

  assert {
    condition     = aws_s3_bucket_versioning.settings.versioning_configuration[0].status == "Enabled"
    error_message = "The settings bucket must be versioned."
  }
  assert {
    condition = alltrue([for k in ["block_public_acls", "block_public_policy", "ignore_public_acls", "restrict_public_buckets"] :
    aws_s3_bucket_public_access_block.settings[k]])
    error_message = "The settings bucket must block all public access."
  }
  assert {
    condition = jsondecode(aws_s3_bucket_policy.settings.policy).Statement == [{
      Sid       = "HTTPSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::rusticle-123456789012-settings", "arn:aws:s3:::rusticle-123456789012-settings/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
    error_message = "The settings bucket must refuse requests that don't use HTTPS."
  }
  assert {
    condition = [for r in aws_s3_bucket_lifecycle_configuration.settings.rule : {
      noncurrent     = [for n in r.noncurrent_version_expiration : n.noncurrent_days]
      delete_markers = [for e in r.expiration : e.expired_object_delete_marker]
      transitions    = length(r.transition)
    }] == [{ noncurrent = [30], delete_markers = [true], transitions = 0 }]
    error_message = "The settings bucket must keep old versions for the recovery window and stay immediately readable."
  }
  assert {
    condition     = aws_s3_bucket.settings.object_lock_enabled != true
    error_message = "The settings bucket must not use Object Lock."
  }
}

run "backup_key_can_add_and_hide_but_not_read_archives_or_destroy" {
  command = plan

  assert {
    condition = [for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Resource if s.Effect == "Deny" && s.Action == ["s3:PutObject"]] == [
      for c in ["glacier-ir", "glacier", "deep-archive"] : ["arn:aws:s3:::rusticle-123456789012-${c}-cold/*"]
    ]
    error_message = "Each cold bucket needs its own rule refusing uploads in another storage class."
  }
  assert {
    condition = [for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Condition if s.Effect == "Deny" && s.Action == ["s3:PutObject"]] == [
      for c in ["GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"] : {
        Null            = { "s3:x-amz-storage-class" = "false" }
        StringNotEquals = { "s3:x-amz-storage-class" = c }
      }
    ]
    error_message = "A cold upload must be refused only when it names a storage class other than its bucket's, so multipart parts still work."
  }
  assert {
    condition = anytrue([for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Effect == "Deny"
      && toset(s.Action) == toset(["s3:GetObject", "s3:RestoreObject", "s3:PutObjectRetention", "s3:BypassGovernanceRetention"])
      && toset(s.Resource) == toset([for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold/*"])
    ])
    error_message = "The backup key must be refused reading, thawing or unlocking archived data."
  }
  assert {
    condition = anytrue([for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Effect == "Deny"
      && s.Action == ["s3:DeleteObjectVersion"]
      && toset(s.Resource) == toset(concat(
        [for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-hot/*"],
        [for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold/*"],
        ["arn:aws:s3:::rusticle-123456789012-settings/*"],
      ))
    ])
    error_message = "The backup key must never permanently delete a version in any bucket."
  }
  assert {
    condition = [for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Resource if s.Effect == "Allow" && contains(s.Action, "sns:Publish")] == [
      ["arn:aws:sns:eu-north-1:123456789012:rusticle-alerts"]
    ]
    error_message = "The backup key may publish only to the alert topic."
  }
}

run "restore_key_can_read_and_thaw_but_not_write" {
  command = plan

  assert {
    condition = toset(flatten([for s in jsondecode(aws_iam_policy.restore.policy).Statement : s.Action])) == toset([
      "s3:ListBucket", "s3:GetObject", "s3:RestoreObject",
    ])
    error_message = "The restore key may only list, read and thaw."
  }
  assert {
    condition = [for s in jsondecode(aws_iam_policy.restore.policy).Statement : s.Resource if contains(s.Action, "s3:RestoreObject")] == [
      [for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold/*"]
    ]
    error_message = "The restore key must be able to thaw every cold bucket."
  }
}

run "keys_use_managed_policies_and_stay_out_of_state" {
  command = plan

  assert {
    condition = {
      for k, a in { backup = aws_iam_user_policy_attachment.backup, restore = aws_iam_user_policy_attachment.restore } : k => a.user
    } == { backup = "rusticle-backup", restore = "rusticle-restore" }
    error_message = "Each identity needs its policy attached as a managed policy."
  }
  assert {
    condition = alltrue([for cmd in [
      "aws iam create-access-key --user-name rusticle-backup",
      "aws iam create-access-key --user-name rusticle-restore",
      "aws iam delete-access-key --user-name rusticle-backup --access-key-id",
      "aws iam delete-access-key --user-name rusticle-restore --access-key-id",
    ] : strcontains(output.key_commands, cmd)])
    error_message = "The output must give the exact commands for creating and deleting both keys."
  }
}
