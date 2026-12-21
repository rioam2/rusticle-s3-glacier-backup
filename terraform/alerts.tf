# AWS's own alarms, which work even when the NAS is dead. They watch the cold
# buckets only: every repository file reaches its cold bucket, and the settings
# bucket holds no snapshots.

variable "alert_email" {
  description = "Address that AWS alerts and budget warnings go to. AWS emails it a link that must be clicked before anything arrives."
  type        = string
  nullable    = false
  validation {
    condition     = can(regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$", var.alert_email))
    error_message = "alert_email must be an email address."
  }
}

variable "monthly_budget_usd" {
  description = "Monthly AWS spending, in US dollars, that Rusticle's resources may reach before AWS emails a warning."
  type        = number
  default     = 10
  nullable    = false
  validation {
    condition     = var.monthly_budget_usd > 0
    error_message = "monthly_budget_usd must be more than 0."
  }
}

variable "missed_backup_alarm_enabled" {
  description = "Whether the missed-backup alarm sends email. Leave it off until the first backup has finished."
  type        = bool
  default     = false
  nullable    = false
}

variable "missed_backup_window_hours" {
  description = "Hours without a new snapshot from any plan before the missed-backup alarm fires. At most 168, CloudWatch's limit."
  type        = number
  default     = 48
  nullable    = false
  validation {
    condition     = var.missed_backup_window_hours >= 1 && var.missed_backup_window_hours <= 168 && floor(var.missed_backup_window_hours) == var.missed_backup_window_hours
    error_message = "missed_backup_window_hours must be a whole number from 1 to 168."
  }
}

variable "mass_deletion_threshold" {
  description = "Delete markers per day, across all cold buckets, above which the mass-deletion alarm fires. Keep it above what maintenance normally removes."
  type        = number
  default     = 500
  nullable    = false
  validation {
    condition     = var.mass_deletion_threshold >= 1 && floor(var.mass_deletion_threshold) == var.mass_deletion_threshold
    error_message = "mass_deletion_threshold must be a whole number of at least 1."
  }
}

locals {
  # Built from their parts so that the policies are known at plan time.
  topic_arn = "arn:aws:sns:${var.region}:${data.aws_caller_identity.current.account_id}"
  bucket_event_topics = {
    new_snapshots  = "${local.topic_arn}:${aws_sns_topic.new_snapshots.name}"
    delete_markers = "${local.topic_arn}:${aws_sns_topic.delete_markers.name}"
  }
}

# Not encrypted: S3 can't publish to a topic that uses the AWS-managed key, and
# messages hold only object names.
resource "aws_sns_topic" "new_snapshots" {
  name = "rusticle-new-snapshots"
}

resource "aws_sns_topic" "delete_markers" {
  name = "rusticle-delete-markers"
}

resource "aws_sns_topic_policy" "new_snapshots" {
  arn    = aws_sns_topic.new_snapshots.arn
  policy = local.bucket_event_policies.new_snapshots
}

resource "aws_sns_topic_policy" "delete_markers" {
  arn    = aws_sns_topic.delete_markers.arn
  policy = local.bucket_event_policies.delete_markers
}

locals {
  bucket_event_policies = { for k, topic in local.bucket_event_topics : k => jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "ColdBuckets"
      Effect    = "Allow"
      Principal = { Service = "s3.amazonaws.com" }
      Action    = "sns:Publish"
      Resource  = topic
      Condition = {
        ArnEquals    = { "aws:SourceArn" = local.cold }
        StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id }
      }
    }]
  }) }
}

# A bucket has one notification configuration, so this resource must own all of it.
resource "aws_s3_bucket_notification" "cold" {
  for_each = toset(local.classes)
  bucket   = module.repository[each.key].buckets.cold

  # rustic writes one file under snapshots/ when a backup ends.
  topic {
    topic_arn     = local.bucket_event_topics.new_snapshots
    events        = ["s3:ObjectCreated:*"]
    filter_prefix = "snapshots/"
  }

  # Deleting a current file only adds a delete marker, because the bucket is versioned.
  topic {
    topic_arn = local.bucket_event_topics.delete_markers
    events    = ["s3:ObjectRemoved:DeleteMarkerCreated"]
  }

  # S3 checks that it may publish before accepting the configuration.
  depends_on = [aws_sns_topic_policy.new_snapshots, aws_sns_topic_policy.delete_markers]
}

resource "aws_cloudwatch_metric_alarm" "missed_backup" {
  alarm_name          = "rusticle-missed-backup"
  alarm_description   = "No snapshot from any plan reached AWS within ${var.missed_backup_window_hours} hours. The NAS or Rusticle may be down."
  namespace           = "AWS/SNS"
  metric_name         = "NumberOfMessagesPublished"
  dimensions          = { TopicName = aws_sns_topic.new_snapshots.name }
  statistic           = "Sum"
  period              = 3600
  evaluation_periods  = var.missed_backup_window_hours
  datapoints_to_alarm = var.missed_backup_window_hours
  comparison_operator = "LessThanThreshold"
  threshold           = 1
  # No message at all is exactly what a dead NAS looks like.
  treat_missing_data = "breaching"
  actions_enabled    = var.missed_backup_alarm_enabled
  alarm_actions      = [local.alert_topic]
  ok_actions         = [local.alert_topic]
}

# Maintenance also adds delete markers, so the threshold must sit above a normal prune.
resource "aws_cloudwatch_metric_alarm" "mass_deletion" {
  alarm_name          = "rusticle-mass-deletion"
  alarm_description   = "More than ${var.mass_deletion_threshold} files were deleted from the cold buckets in 24 hours. If Rusticle didn't do this, the backup key may be stolen."
  namespace           = "AWS/SNS"
  metric_name         = "NumberOfMessagesPublished"
  dimensions          = { TopicName = aws_sns_topic.delete_markers.name }
  statistic           = "Sum"
  period              = 86400
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = var.mass_deletion_threshold
  treat_missing_data  = "notBreaching"
  actions_enabled     = true
  alarm_actions       = [local.alert_topic]
}

resource "aws_sns_topic_subscription" "alert_email" {
  topic_arn = local.alert_topic
  protocol  = "email"
  endpoint  = var.alert_email
}

# Counts only resources tagged Project=rusticle, and stays at $0 until that tag
# is activated as a cost allocation tag in Billing.
resource "aws_budgets_budget" "monthly" {
  name         = "rusticle-monthly"
  budget_type  = "COST"
  time_unit    = "MONTHLY"
  limit_amount = tostring(var.monthly_budget_usd)
  limit_unit   = "USD"

  cost_filter {
    name   = "TagKeyValue"
    values = [format("user:Project$%s", local.project_tag)]
  }

  notification {
    notification_type          = "ACTUAL"
    comparison_operator        = "GREATER_THAN"
    threshold                  = 80
    threshold_type             = "PERCENTAGE"
    subscriber_email_addresses = [var.alert_email]
  }

  notification {
    notification_type          = "FORECASTED"
    comparison_operator        = "GREATER_THAN"
    threshold                  = 100
    threshold_type             = "PERCENTAGE"
    subscriber_email_addresses = [var.alert_email]
  }
}
