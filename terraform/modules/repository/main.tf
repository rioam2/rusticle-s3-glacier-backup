# One repository's buckets. rustic writes every file to the cold bucket, and a
# copy of everything except data packs to the hot bucket.
terraform {
  required_providers {
    aws = { source = "hashicorp/aws" }
  }
}

variable "storage_class" {
  description = "S3 storage class of the repository's data: GLACIER_IR, GLACIER or DEEP_ARCHIVE."
  type        = string
  nullable    = false
  validation {
    condition     = contains(keys(local.minimum_days), var.storage_class)
    error_message = "storage_class must be GLACIER_IR, GLACIER or DEEP_ARCHIVE."
  }
}

variable "hot_bucket_name" {
  type     = string
  nullable = false
}

variable "cold_bucket_name" {
  type     = string
  nullable = false
}

variable "recovery_window_days" {
  description = "Days AWS keeps deleted or replaced versions so that an admin can bring them back."
  type        = number
  default     = 90
  nullable    = false
  validation {
    condition     = var.recovery_window_days >= 1 && floor(var.recovery_window_days) == var.recovery_window_days
    error_message = "recovery_window_days must be a whole number of at least 1."
  }
}

locals {
  names = { hot = var.hot_bucket_name, cold = var.cold_bucket_name }
  # AWS's minimum storage duration for each class, which is also the lock length.
  minimum_days = { GLACIER_IR = 90, GLACIER = 90, DEEP_ARCHIVE = 180 }
}

resource "aws_s3_bucket" "this" {
  for_each = local.names
  bucket   = each.value
  # The hot bucket has no lock: rustic replaces its metadata often, and a lock
  # wouldn't stop deletes, which only add delete markers.
  object_lock_enabled = each.key == "cold"
  lifecycle {
    prevent_destroy = true
  }
}

# rustic already encrypts contents; SSE-S3 is the baseline.
resource "aws_s3_bucket_server_side_encryption_configuration" "this" {
  for_each = aws_s3_bucket.this
  bucket   = each.value.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_versioning" "this" {
  for_each = aws_s3_bucket.this
  bucket   = each.value.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_public_access_block" "this" {
  for_each                = aws_s3_bucket.this
  bucket                  = each.value.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_policy" "this" {
  for_each = aws_s3_bucket.this
  bucket   = each.value.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "HTTPSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::${each.value.bucket}", "arn:aws:s3:::${each.value.bucket}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.this]
}

resource "aws_s3_bucket_object_lock_configuration" "cold" {
  bucket = aws_s3_bucket.this["cold"].id
  rule {
    default_retention {
      mode = "GOVERNANCE"
      days = local.minimum_days[var.storage_class]
    }
  }
}

resource "aws_s3_bucket_lifecycle_configuration" "this" {
  for_each = aws_s3_bucket.this
  bucket   = each.value.id
  rule {
    id     = "recovery-window"
    status = "Enabled"
    filter {}
    noncurrent_version_expiration {
      noncurrent_days = var.recovery_window_days
    }
    expiration {
      expired_object_delete_marker = true
    }
    abort_incomplete_multipart_upload {
      days_after_initiation = 1
    }
    # Only a fallback: S3 skips objects under 128 KB, so rustic sets the class on every write.
    dynamic "transition" {
      for_each = each.key == "cold" ? [var.storage_class] : []
      content {
        days          = 0
        storage_class = transition.value
      }
    }
  }
  # The lifecycle rules need versioning to be on first.
  depends_on = [aws_s3_bucket_versioning.this]
}

# A repository can't change class: its packs are already stored and locked in
# the old one. Replacing this resource is refused, so a class change fails at plan.
resource "terraform_data" "storage_class_guard" {
  triggers_replace = var.storage_class
  lifecycle {
    prevent_destroy = true
  }
}

output "buckets" {
  description = "Names of the hot and cold buckets."
  value       = { for k, b in aws_s3_bucket.this : k => b.bucket }
}
