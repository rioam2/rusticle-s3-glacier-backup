# The settings bucket holds Rusticle's encrypted settings copy. It is read
# often, so it uses immediately readable storage and has no Object Lock.
resource "aws_s3_bucket" "settings" {
  bucket              = "rusticle-${data.aws_caller_identity.current.account_id}-settings"
  object_lock_enabled = false
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "settings" {
  bucket = aws_s3_bucket.settings.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_versioning" "settings" {
  bucket = aws_s3_bucket.settings.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_public_access_block" "settings" {
  bucket                  = aws_s3_bucket.settings.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_policy" "settings" {
  bucket = aws_s3_bucket.settings.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "HTTPSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::${aws_s3_bucket.settings.bucket}", "arn:aws:s3:::${aws_s3_bucket.settings.bucket}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.settings]
}

resource "aws_s3_bucket_lifecycle_configuration" "settings" {
  bucket = aws_s3_bucket.settings.id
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
  }
  depends_on = [aws_s3_bucket_versioning.settings]
}

output "settings_block" {
  description = "Paste this into Rusticle. It holds no secrets."
  value = jsonencode({
    version = 1
    region  = var.region
    # Fixed order, so the block reads the same every time.
    repositories = [for class in local.classes : {
      class = class
      hot   = module.repository[class].buckets.hot
      cold  = module.repository[class].buckets.cold
    }]
    settings_bucket = aws_s3_bucket.settings.bucket
    # For the key commands in the recovery kit.
    user_names = { backup = aws_iam_user.backup.name, restore = aws_iam_user.restore.name }
  })
}
