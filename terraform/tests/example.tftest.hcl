# Plans the example configuration against a stand-in AWS provider, so no account is needed.
mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
}

variables {
  region      = "eu-north-1"
  alert_email = "alerts@example.com"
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
      user_names      = { backup = "rusticle-backup", restore = "rusticle-restore" }
    }
    error_message = "The settings block must be versioned JSON naming the region, every repository, the settings bucket and the users, and nothing else."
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
    condition = {
      for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Condition.StringNotEquals["s3:x-amz-storage-class"] => s.Resource
      if s.Effect == "Deny" && s.Action == ["s3:PutObject"]
      } == {
      GLACIER_IR   = ["arn:aws:s3:::rusticle-123456789012-glacier-ir-cold/*"]
      GLACIER      = ["arn:aws:s3:::rusticle-123456789012-glacier-cold/*"]
      DEEP_ARCHIVE = ["arn:aws:s3:::rusticle-123456789012-deep-archive-cold/*"]
      STANDARD = [
        "arn:aws:s3:::rusticle-123456789012-glacier-ir-hot/*",
        "arn:aws:s3:::rusticle-123456789012-glacier-hot/*",
        "arn:aws:s3:::rusticle-123456789012-deep-archive-hot/*",
        "arn:aws:s3:::rusticle-123456789012-settings/*",
      ]
    }
    error_message = "Each cold bucket must refuse uploads in another storage class than its own, and the hot and settings buckets any but STANDARD."
  }
  assert {
    condition = alltrue([for s in jsondecode(aws_iam_policy.backup.policy).Statement :
      s.Condition.Null == { "s3:x-amz-storage-class" = "false" } && toset(keys(s.Condition)) == toset(["Null", "StringNotEquals"])
    if s.Effect == "Deny" && s.Action == ["s3:PutObject"]])
    error_message = "An upload must be refused only when it names a storage class, so multipart parts and uploads that name none still work."
  }
  assert {
    condition = anytrue([for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Effect == "Deny"
      && toset(s.Action) == toset(["s3:RestoreObject", "s3:PutObjectRetention", "s3:BypassGovernanceRetention"])
      && toset(s.Resource) == toset([for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold/*"])
    ])
    error_message = "The backup key must be refused thawing or unlocking archived data."
  }
  assert {
    condition = [for s in jsondecode(aws_iam_policy.backup.policy).Statement : toset(s.NotResource) if s.Effect == "Deny" && s.Action == ["s3:GetObject"]] == [
      toset(concat(
        [for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-hot/*"],
        [for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold/config"],
        ["arn:aws:s3:::rusticle-123456789012-settings/*"],
      ))
    ]
    error_message = "The backup key must be refused reading every cold object except config."
  }
  assert {
    condition = toset([
      for r in flatten([for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Resource if s.Effect == "Allow" && contains(s.Action, "s3:GetObject")]) : r
      if strcontains(r, "-cold")
    ]) == toset([for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold/config"])
    error_message = "The backup key must be able to read config in every cold bucket, which rustic init checks, and nothing else there."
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
    condition = [for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Resource if s.Effect == "Deny" && contains(s.Action, "s3:PutLifecycleConfiguration")
    && contains(s.Action, "s3:PutBucketVersioning") && contains(s.Action, "s3:PutBucketPolicy")] == [["*"]]
    error_message = "The backup key must be refused changing the settings of any bucket."
  }
  assert {
    condition = [for s in jsondecode(aws_iam_policy.backup.policy).Statement : s.Resource if s.Effect == "Allow" && contains(s.Action, "sns:Publish")] == [
      ["arn:aws:sns:eu-north-1:123456789012:rusticle-alerts"]
    ]
    error_message = "The backup key may publish only to the alert topic."
  }
}

run "backup_policy_fits_in_a_managed_policy_with_the_longest_names" {
  command = plan
  variables {
    region = "ap-southeast-1" # no region has a longer name
    bucket_names = { for i, class in ["GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"] : class => {
      hot  = format("%059d-hot", i) # 63 characters, which is S3's limit
      cold = format("%058d-cold", i)
    } }
  }

  assert {
    condition     = length(aws_iam_policy.backup.policy) <= 6144
    error_message = "AWS refuses a managed policy of more than 6,144 characters. This one has ${length(aws_iam_policy.backup.policy)}."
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

run "missed_backup_alarm_fires_when_no_snapshot_arrives_and_starts_disabled" {
  command = plan

  assert {
    condition = {
      namespace  = aws_cloudwatch_metric_alarm.missed_backup.namespace
      metric     = aws_cloudwatch_metric_alarm.missed_backup.metric_name
      topic      = aws_cloudwatch_metric_alarm.missed_backup.dimensions.TopicName
      statistic  = aws_cloudwatch_metric_alarm.missed_backup.statistic
      period     = aws_cloudwatch_metric_alarm.missed_backup.period
      evaluated  = aws_cloudwatch_metric_alarm.missed_backup.evaluation_periods
      datapoints = aws_cloudwatch_metric_alarm.missed_backup.datapoints_to_alarm
      operator   = aws_cloudwatch_metric_alarm.missed_backup.comparison_operator
      threshold  = aws_cloudwatch_metric_alarm.missed_backup.threshold
      missing    = aws_cloudwatch_metric_alarm.missed_backup.treat_missing_data
      } == {
      namespace  = "AWS/SNS"
      metric     = "NumberOfMessagesPublished"
      topic      = "rusticle-new-snapshots"
      statistic  = "Sum"
      period     = 3600
      evaluated  = 48
      datapoints = 48
      operator   = "LessThanThreshold"
      threshold  = 1
      missing    = "breaching"
    }
    error_message = "The missed-backup alarm must fire after 48 hours in a row without a new snapshot, and treat silence as missed."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.missed_backup.actions_enabled == false
    error_message = "The missed-backup alarm must start disabled, so the first upload doesn't set it off."
  }
  assert {
    condition = alltrue([for a in [aws_cloudwatch_metric_alarm.missed_backup.alarm_actions, aws_cloudwatch_metric_alarm.missed_backup.ok_actions] :
    a == toset(["arn:aws:sns:eu-north-1:123456789012:rusticle-alerts"])])
    error_message = "The missed-backup alarm must email both when it fires and when backups return."
  }
}

run "missed_backup_alarm_can_be_enabled_and_its_window_changed" {
  command = plan
  variables {
    missed_backup_alarm_enabled = true
    missed_backup_window_hours  = 168
  }

  assert {
    condition     = aws_cloudwatch_metric_alarm.missed_backup.actions_enabled
    error_message = "The missed-backup alarm must be enabled when asked."
  }
  assert {
    condition = [aws_cloudwatch_metric_alarm.missed_backup.evaluation_periods, aws_cloudwatch_metric_alarm.missed_backup.datapoints_to_alarm,
    aws_cloudwatch_metric_alarm.missed_backup.period] == [168, 168, 3600]
    error_message = "The window must be stored on the alarm itself, so it can be read back from AWS."
  }
}

run "missed_backup_window_cannot_exceed_7_days" {
  command = plan
  variables {
    missed_backup_window_hours = 169
  }
  expect_failures = [var.missed_backup_window_hours]
}

run "every_cold_bucket_reports_new_snapshots_and_the_settings_bucket_does_not" {
  command = plan

  assert {
    condition = {
      for c, n in aws_s3_bucket_notification.cold : n.bucket => [for t in n.topic : [t.topic_arn, toset(t.events), t.filter_prefix]
      if t.topic_arn == "arn:aws:sns:eu-north-1:123456789012:rusticle-new-snapshots"]
      } == {
      for c in ["glacier-ir", "glacier", "deep-archive"] : "rusticle-123456789012-${c}-cold" => [
        ["arn:aws:sns:eu-north-1:123456789012:rusticle-new-snapshots", toset(["s3:ObjectCreated:*"]), "snapshots/"]
      ]
    }
    error_message = "Each cold bucket, and no other, must report new snapshots to the topic the missed-backup alarm watches."
  }
}

run "mass_deletion_alarm_fires_on_many_delete_markers_in_a_day" {
  command = plan

  assert {
    condition = {
      metric    = aws_cloudwatch_metric_alarm.mass_deletion.metric_name
      topic     = aws_cloudwatch_metric_alarm.mass_deletion.dimensions.TopicName
      statistic = aws_cloudwatch_metric_alarm.mass_deletion.statistic
      period    = aws_cloudwatch_metric_alarm.mass_deletion.period
      evaluated = aws_cloudwatch_metric_alarm.mass_deletion.evaluation_periods
      operator  = aws_cloudwatch_metric_alarm.mass_deletion.comparison_operator
      threshold = aws_cloudwatch_metric_alarm.mass_deletion.threshold
      missing   = aws_cloudwatch_metric_alarm.mass_deletion.treat_missing_data
      enabled   = aws_cloudwatch_metric_alarm.mass_deletion.actions_enabled
      actions   = aws_cloudwatch_metric_alarm.mass_deletion.alarm_actions
      } == {
      metric    = "NumberOfMessagesPublished"
      topic     = "rusticle-delete-markers"
      statistic = "Sum"
      period    = 86400
      evaluated = 1
      operator  = "GreaterThanThreshold"
      threshold = 500
      missing   = "notBreaching"
      enabled   = true
      actions   = toset(["arn:aws:sns:eu-north-1:123456789012:rusticle-alerts"])
    }
    error_message = "The mass-deletion alarm must email when more than 500 delete markers appear in a day, and stay quiet when there are none."
  }
  assert {
    condition = {
      for c, n in aws_s3_bucket_notification.cold : n.bucket => [for t in n.topic : [toset(t.events), t.filter_prefix == null]
      if t.topic_arn == "arn:aws:sns:eu-north-1:123456789012:rusticle-delete-markers"]
      } == {
      for c in ["glacier-ir", "glacier", "deep-archive"] : "rusticle-123456789012-${c}-cold" => [
        [toset(["s3:ObjectRemoved:DeleteMarkerCreated"]), true]
      ]
    }
    error_message = "Each cold bucket must report every delete marker to the topic the mass-deletion alarm watches."
  }
}

run "mass_deletion_threshold_can_be_changed" {
  command = plan
  variables {
    mass_deletion_threshold = 2000
  }

  assert {
    condition     = aws_cloudwatch_metric_alarm.mass_deletion.threshold == 2000
    error_message = "The threshold must be stored on the alarm itself, so it can be read back from AWS."
  }
}

run "only_the_cold_buckets_of_this_account_may_publish_bucket_events" {
  command = plan

  assert {
    condition = [for p in [aws_sns_topic_policy.new_snapshots, aws_sns_topic_policy.delete_markers] : jsondecode(p.policy).Statement] == [
      for t in ["rusticle-new-snapshots", "rusticle-delete-markers"] : [{
        Sid       = "ColdBuckets"
        Effect    = "Allow"
        Principal = { Service = "s3.amazonaws.com" }
        Action    = "sns:Publish"
        Resource  = "arn:aws:sns:eu-north-1:123456789012:${t}"
        Condition = {
          ArnEquals    = { "aws:SourceArn" = [for c in ["glacier-ir", "glacier", "deep-archive"] : "arn:aws:s3:::rusticle-123456789012-${c}-cold"] }
          StringEquals = { "aws:SourceAccount" = "123456789012" }
        }
      }]
    ]
    error_message = "Only the three cold buckets, in this account, may publish to the bucket event topics."
  }
}

run "alerts_are_emailed" {
  command = plan

  assert {
    condition = [aws_sns_topic_subscription.alert_email.topic_arn, aws_sns_topic_subscription.alert_email.protocol, aws_sns_topic_subscription.alert_email.endpoint] == [
      "arn:aws:sns:eu-north-1:123456789012:rusticle-alerts", "email", "alerts@example.com",
    ]
    error_message = "The alert topic must email the given address."
  }
}

run "alert_email_must_be_an_address" {
  command = plan
  variables {
    alert_email = "not an address"
  }
  expect_failures = [var.alert_email]
}

run "monthly_budget_warns_before_and_at_the_limit" {
  command = plan
  variables {
    monthly_budget_usd = 25
  }

  assert {
    condition = {
      type   = aws_budgets_budget.monthly.budget_type
      period = aws_budgets_budget.monthly.time_unit
      limit  = [tonumber(aws_budgets_budget.monthly.limit_amount), aws_budgets_budget.monthly.limit_unit]
      filter = toset([for f in aws_budgets_budget.monthly.cost_filter : "${f.name} ${join(",", f.values)}"])
      } == {
      type   = "COST"
      period = "MONTHLY"
      limit  = [25, "USD"]
      filter = toset(["TagKeyValue user:Project$rusticle"])
    }
    error_message = "The budget must count this month's cost of everything tagged Project=rusticle against the chosen limit."
  }
  assert {
    condition = toset([for n in aws_budgets_budget.monthly.notification : {
      kind      = n.notification_type
      operator  = n.comparison_operator
      threshold = n.threshold
      unit      = n.threshold_type
      to        = n.subscriber_email_addresses
      }]) == toset([
      { kind = "ACTUAL", operator = "GREATER_THAN", threshold = 80, unit = "PERCENTAGE", to = toset(["alerts@example.com"]) },
      { kind = "FORECASTED", operator = "GREATER_THAN", threshold = 100, unit = "PERCENTAGE", to = toset(["alerts@example.com"]) },
    ])
    error_message = "The budget must email at 80% of actual spending and when the forecast passes 100%."
  }
}

run "user_names_can_be_overridden" {
  command = plan
  variables {
    user_names = { backup = "existing-writer" }
  }

  assert {
    condition     = output.user_names == { backup = "existing-writer", restore = "rusticle-restore" }
    error_message = "An existing user's name must be usable, and the other user keeps its default name."
  }
  assert {
    condition     = [aws_iam_user.backup.name, aws_iam_user_policy_attachment.backup.user] == ["existing-writer", "existing-writer"]
    error_message = "The backup policy must be attached to the existing user."
  }
  assert {
    condition     = strcontains(output.key_commands, "aws iam create-access-key --user-name existing-writer\n")
    error_message = "The key commands must name the existing user."
  }
}
