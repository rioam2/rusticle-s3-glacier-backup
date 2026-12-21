# Plans the repository module against a stand-in AWS provider, so no account is needed.
mock_provider "aws" {}

variables {
  hot_bucket_name  = "example-hot"
  cold_bucket_name = "example-cold"
}

run "instant_retrieval_locks_for_90_days" {
  command = plan
  module { source = "./modules/repository" }
  variables { storage_class = "GLACIER_IR" }

  assert {
    condition     = [for r in aws_s3_bucket_object_lock_configuration.cold.rule[0].default_retention : [r.mode, r.days]] == [["GOVERNANCE", 90]]
    error_message = "Instant Retrieval must lock in governance mode for 90 days."
  }
}

run "flexible_retrieval_locks_for_90_days" {
  command = plan
  module { source = "./modules/repository" }
  variables { storage_class = "GLACIER" }

  assert {
    condition     = [for r in aws_s3_bucket_object_lock_configuration.cold.rule[0].default_retention : [r.mode, r.days]] == [["GOVERNANCE", 90]]
    error_message = "Flexible Retrieval must lock in governance mode for 90 days."
  }
}

run "deep_archive_locks_for_180_days" {
  command = plan
  module { source = "./modules/repository" }
  variables { storage_class = "DEEP_ARCHIVE" }

  assert {
    condition     = [for r in aws_s3_bucket_object_lock_configuration.cold.rule[0].default_retention : [r.mode, r.days]] == [["GOVERNANCE", 180]]
    error_message = "Deep Archive must lock in governance mode for 180 days."
  }
}

run "both_buckets_are_versioned_private_and_https_only" {
  command = plan
  module { source = "./modules/repository" }
  variables { storage_class = "GLACIER" }

  assert {
    condition     = [for b in [aws_s3_bucket_versioning.this["hot"], aws_s3_bucket_versioning.this["cold"]] : b.versioning_configuration[0].status] == ["Enabled", "Enabled"]
    error_message = "Both buckets must be versioned."
  }
  assert {
    condition = alltrue(flatten([for b in [aws_s3_bucket_public_access_block.this["hot"], aws_s3_bucket_public_access_block.this["cold"]] : [
      b.block_public_acls, b.block_public_policy, b.ignore_public_acls, b.restrict_public_buckets,
    ]]))
    error_message = "Both buckets must block all public access."
  }
  assert {
    condition = [for p in [aws_s3_bucket_policy.this["hot"], aws_s3_bucket_policy.this["cold"]] : jsondecode(p.policy).Statement] == [for b in ["example-hot", "example-cold"] : [{
      Sid       = "HTTPSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::${b}", "arn:aws:s3:::${b}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]]
    error_message = "Both buckets must refuse requests that don't use HTTPS."
  }
  assert {
    condition = [for e in values(aws_s3_bucket_server_side_encryption_configuration.this) :
    one(one(e.rule).apply_server_side_encryption_by_default).sse_algorithm] == ["AES256", "AES256"]
    error_message = "Both buckets must use SSE-S3."
  }
}

run "old_versions_expire_after_90_days_by_default" {
  command = plan
  module { source = "./modules/repository" }
  variables { storage_class = "DEEP_ARCHIVE" }

  assert {
    condition = {
      for k, l in aws_s3_bucket_lifecycle_configuration.this : k => [for r in l.rule : {
        status         = r.status
        noncurrent     = [for n in r.noncurrent_version_expiration : n.noncurrent_days]
        delete_markers = [for e in r.expiration : e.expired_object_delete_marker]
        abort_days     = [for a in r.abort_incomplete_multipart_upload : a.days_after_initiation]
        transitions    = [for t in r.transition : [t.days, t.storage_class]]
      }]
      } == {
      hot  = [{ status = "Enabled", noncurrent = [90], delete_markers = [true], abort_days = [1], transitions = [] }]
      cold = [{ status = "Enabled", noncurrent = [90], delete_markers = [true], abort_days = [1], transitions = [[0, "DEEP_ARCHIVE"]] }]
    }
    error_message = "Both buckets must expire old versions after 90 days, clear lone delete markers and abandoned uploads; cold must fall back to its class."
  }
}

run "recovery_window_can_be_changed" {
  command = plan
  module { source = "./modules/repository" }
  variables {
    storage_class        = "GLACIER_IR"
    recovery_window_days = 30
  }

  assert {
    condition     = [for l in values(aws_s3_bucket_lifecycle_configuration.this) : l.rule[0].noncurrent_version_expiration[0].noncurrent_days] == [30, 30]
    error_message = "The recovery window must apply to both buckets."
  }
}
