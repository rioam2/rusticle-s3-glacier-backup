# An invented setup from before Rusticle: one Deep Archive repository defined at
# the root, inline policies, and thaws through S3 Batch Operations.
# scripts/check-adoption.sh applies it to a local test server, then follows
# docs/guides/adopt-existing-setup.md. Every name here is made up.
terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = "eu-north-1"
  default_tags {
    tags = { Project = "nas-archive" }
  }
}

data "aws_caller_identity" "current" {}

locals {
  buckets = {
    hot  = aws_s3_bucket.hot.id
    cold = aws_s3_bucket.cold.id
    work = aws_s3_bucket.work.id
  }
  cold_arn = "arn:aws:s3:::${aws_s3_bucket.cold.id}"
}

resource "aws_s3_bucket" "hot" {
  bucket = "example-nas-hot"
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket" "cold" {
  bucket              = "example-nas-cold"
  object_lock_enabled = true
  lifecycle {
    prevent_destroy = true
  }
}

resource "terraform_data" "class_guard" {
  triggers_replace = "DEEP_ARCHIVE"
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_versioning" "hot" {
  bucket = aws_s3_bucket.hot.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_versioning" "cold" {
  bucket = aws_s3_bucket.cold.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_object_lock_configuration" "cold" {
  bucket = aws_s3_bucket.cold.id
  rule {
    default_retention {
      mode = "GOVERNANCE"
      days = 180
    }
  }
}

resource "aws_s3_bucket_lifecycle_configuration" "hot" {
  bucket = aws_s3_bucket.hot.id
  rule {
    id     = "old-versions"
    status = "Enabled"
    filter {}
    noncurrent_version_expiration {
      noncurrent_days = 120
    }
  }
  depends_on = [aws_s3_bucket_versioning.hot]
}

resource "aws_s3_bucket_lifecycle_configuration" "cold" {
  bucket = aws_s3_bucket.cold.id
  rule {
    id     = "to-archive"
    status = "Enabled"
    filter {}
    transition {
      days          = 0
      storage_class = "DEEP_ARCHIVE"
    }
  }
  rule {
    id     = "old-versions"
    status = "Enabled"
    filter {}
    noncurrent_version_expiration {
      noncurrent_days = 120
    }
  }
  depends_on = [aws_s3_bucket_versioning.cold]
}

resource "aws_s3_bucket_public_access_block" "all" {
  for_each                = local.buckets
  bucket                  = each.value
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "all" {
  for_each = local.buckets
  bucket   = each.value
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_policy" "all" {
  for_each = local.buckets
  bucket   = each.value
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "TLSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::${each.value}", "arn:aws:s3:::${each.value}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.all]
}

# Users with inline policies.
resource "aws_iam_user" "writer" {
  name = "example-nas-writer"
}

resource "aws_iam_user" "reader" {
  name = "example-nas-reader"
}

resource "aws_iam_user_policy" "writer" {
  name = "write"
  user = aws_iam_user.writer.name
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = ["s3:ListBucket"], Resource = [for b in ["hot", "cold"] : "arn:aws:s3:::${local.buckets[b]}"] },
      { Effect = "Allow", Action = ["s3:PutObject", "s3:DeleteObject"], Resource = [for b in ["hot", "cold"] : "arn:aws:s3:::${local.buckets[b]}/*"] },
    ]
  })
}

resource "aws_iam_user_policy" "reader" {
  name = "read"
  user = aws_iam_user.reader.name
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = ["s3:ListBucket"], Resource = [for b in values(local.buckets) : "arn:aws:s3:::${b}"] },
      { Effect = "Allow", Action = ["s3:GetObject"], Resource = [for b in values(local.buckets) : "arn:aws:s3:::${b}/*"] },
      { Effect = "Allow", Action = ["s3:PutObject"], Resource = "arn:aws:s3:::${local.buckets.work}/*" },
      { Effect = "Allow", Action = ["s3:CreateJob", "s3:DescribeJob"], Resource = "*" },
      { Effect = "Allow", Action = ["iam:PassRole"], Resource = aws_iam_role.batch.arn },
      { Effect = "Allow", Action = ["sqs:ReceiveMessage", "sqs:DeleteMessage"], Resource = aws_sqs_queue.thawed.arn },
    ]
  })
}

# Thaws through Batch Operations: manifests and reports in a work bucket, a role
# for the jobs, and a queue that hears when an object is readable.
resource "aws_s3_bucket" "work" {
  bucket = "example-nas-work"
}

resource "aws_iam_role" "batch" {
  name = "example-nas-batch"
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "sts:AssumeRole", Principal = { Service = "batchoperations.s3.amazonaws.com" } }]
  })
}

resource "aws_iam_role_policy" "batch" {
  name = "thaw"
  role = aws_iam_role.batch.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = ["s3:RestoreObject"], Resource = "${local.cold_arn}/*" },
      { Effect = "Allow", Action = ["s3:GetObject", "s3:PutObject"], Resource = "arn:aws:s3:::${local.buckets.work}/*" },
    ]
  })
}

resource "aws_sqs_queue" "thawed" {
  name = "example-nas-thawed"
}

resource "aws_sqs_queue_policy" "thawed" {
  queue_url = aws_sqs_queue.thawed.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Action    = "sqs:SendMessage"
      Principal = { Service = "s3.amazonaws.com" }
      Resource  = aws_sqs_queue.thawed.arn
      Condition = { ArnEquals = { "aws:SourceArn" = local.cold_arn } }
    }]
  })
}

# Monitoring. The budget is left out, because the test server can't hold one.
resource "aws_sns_topic" "alerts" {
  name = "example-nas-alerts"
}

resource "aws_sns_topic" "snapshots" {
  name = "example-nas-snapshots"
}

resource "aws_sns_topic_policy" "snapshots" {
  arn = aws_sns_topic.snapshots.arn
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Action    = "sns:Publish"
      Principal = { Service = "s3.amazonaws.com" }
      Resource  = aws_sns_topic.snapshots.arn
      Condition = {
        ArnEquals    = { "aws:SourceArn" = local.cold_arn }
        StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id }
      }
    }]
  })
}

resource "aws_s3_bucket_notification" "cold" {
  bucket = aws_s3_bucket.cold.id
  queue {
    queue_arn = aws_sqs_queue.thawed.arn
    events    = ["s3:ObjectRestore:Completed"]
  }
  topic {
    topic_arn     = aws_sns_topic.snapshots.arn
    events        = ["s3:ObjectCreated:*"]
    filter_prefix = "snapshots/"
  }
  depends_on = [aws_sqs_queue_policy.thawed, aws_sns_topic_policy.snapshots]
}

resource "aws_cloudwatch_metric_alarm" "missed_backup" {
  alarm_name          = "example-nas-missed-backup"
  namespace           = "AWS/SNS"
  metric_name         = "NumberOfMessagesPublished"
  dimensions          = { TopicName = aws_sns_topic.snapshots.name }
  statistic           = "Sum"
  period              = 3600
  evaluation_periods  = 24
  threshold           = 1
  comparison_operator = "LessThanThreshold"
  treat_missing_data  = "breaching"
  alarm_actions       = [aws_sns_topic.alerts.arn]
}
