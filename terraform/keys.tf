# The backup and restore identities. Terraform creates the users and their
# policies but never their keys, so no secret enters the state: the user runs
# the printed commands instead.
variable "user_names" {
  description = "IAM user names to use instead of the default ones, for example to adopt users that already exist."
  type = object({
    backup  = optional(string, "rusticle-backup")
    restore = optional(string, "rusticle-restore")
  })
  default  = {}
  nullable = false
}

locals {
  classes  = ["GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"]
  hot      = [for c in local.classes : "arn:aws:s3:::${module.repository[c].buckets.hot}"]
  cold     = [for c in local.classes : "arn:aws:s3:::${module.repository[c].buckets.cold}"]
  settings = "arn:aws:s3:::${aws_s3_bucket.settings.bucket}"
  # Built from its parts so that the policies are known at plan time.
  alert_topic = "arn:aws:sns:${var.region}:${data.aws_caller_identity.current.account_id}:${aws_sns_topic.alerts.name}"
}

# Rusticle's alerts. Not encrypted: S3 and CloudWatch can't publish to a topic
# that uses the AWS-managed key, and messages hold no backup data.
resource "aws_sns_topic" "alerts" {
  name = "rusticle-alerts"
}

resource "aws_iam_user" "backup" {
  name = var.user_names.backup
}

resource "aws_iam_user" "restore" {
  name = var.user_names.restore
}

# Managed policies, because AWS limits a user's inline policies to 2,048 characters.
resource "aws_iam_policy" "backup" {
  name        = "rusticle-backup"
  description = "Adds and hides backup data. Can't read archived data, permanently delete a version or change settings."
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat([
      {
        # Listings also report thaw status, because HeadObject on a cold object counts as GetObject.
        Sid      = "ListAndReadSettings"
        Effect   = "Allow"
        Action   = ["s3:ListBucket", "s3:ListBucketVersions", "s3:GetLifecycleConfiguration"]
        Resource = concat(local.hot, local.cold, [local.settings])
      },
      {
        Sid      = "ReadLockLength"
        Effect   = "Allow"
        Action   = ["s3:GetBucketObjectLockConfiguration"]
        Resource = local.cold
      },
      {
        Sid      = "HotObjects"
        Effect   = "Allow"
        Action   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"]
        Resource = [for b in local.hot : "${b}/*"]
      },
      {
        Sid      = "ColdObjects"
        Effect   = "Allow"
        Action   = ["s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"]
        Resource = [for b in local.cold : "${b}/*"]
      },
      {
        # rustic init checks that config doesn't exist yet, with HeadObject.
        Sid      = "ColdConfig"
        Effect   = "Allow"
        Action   = ["s3:GetObject"]
        Resource = [for b in local.cold : "${b}/config"]
      },
      {
        # Conditional writes with If-Match need GetObject as well as PutObject.
        Sid      = "SettingsCopy"
        Effect   = "Allow"
        Action   = ["s3:GetObject", "s3:PutObject"]
        Resource = ["${local.settings}/*"]
      },
      {
        # Everything but what the statements above allow, because a deny on every
        # cold object would also refuse config.
        Sid         = "DenyOtherReads"
        Effect      = "Deny"
        Action      = ["s3:GetObject"]
        NotResource = concat([for b in concat(local.hot, [local.settings]) : "${b}/*"], [for b in local.cold : "${b}/config"])
      },
      {
        Sid      = "DenyColdThawAndUnlock"
        Effect   = "Deny"
        Action   = ["s3:RestoreObject", "s3:PutObjectRetention", "s3:BypassGovernanceRetention"]
        Resource = [for b in local.cold : "${b}/*"]
      },
      {
        Sid      = "DenyVersionDelete"
        Effect   = "Deny"
        Action   = ["s3:DeleteObjectVersion"]
        Resource = [for b in concat(local.hot, local.cold, [local.settings]) : "${b}/*"]
      },
      {
        # On every bucket, because naming them all would take the policy past
        # AWS's 6,144 characters if the names are long.
        Sid    = "DenyBucketChanges"
        Effect = "Deny"
        Action = [
          "s3:PutBucketPolicy",
          "s3:DeleteBucketPolicy",
          "s3:PutBucketVersioning",
          "s3:PutLifecycleConfiguration",
          "s3:PutBucketObjectLockConfiguration",
          "s3:PutBucketNotification",
        ]
        Resource = ["*"]
      },
      {
        # Alarm state and storage metrics. CloudWatch can't limit metric reads to resources.
        Sid      = "ReadAlarmsAndMetrics"
        Effect   = "Allow"
        Action   = ["cloudwatch:DescribeAlarms", "cloudwatch:GetMetricData", "cloudwatch:GetMetricStatistics"]
        Resource = ["*"]
      },
      {
        # GetTopicAttributes shows whether the alert email is confirmed.
        Sid      = "Alerts"
        Effect   = "Allow"
        Action   = ["sns:Publish", "sns:GetTopicAttributes"]
        Resource = [local.alert_topic]
      },
      {
        # Archived, a hot file or the settings copy couldn't be read without a thaw.
        # Like ColdClass below, it lets uploads through that name no class.
        Sid       = "HotAndSettingsClass"
        Effect    = "Deny"
        Action    = ["s3:PutObject"]
        Resource  = [for b in concat(local.hot, [local.settings]) : "${b}/*"]
        Condition = { Null = { "s3:x-amz-storage-class" = "false" }, StringNotEquals = { "s3:x-amz-storage-class" = "STANDARD" } }
      },
      ],
      # Only refuses uploads that name another class: UploadPart and
      # CompleteMultipartUpload send no class header, so allowing only the right
      # class would break multipart uploads.
      [for i, c in local.classes : {
        Sid       = "ColdClass${replace(c, "_", "")}"
        Effect    = "Deny"
        Action    = ["s3:PutObject"]
        Resource  = ["${local.cold[i]}/*"]
        Condition = { Null = { "s3:x-amz-storage-class" = "false" }, StringNotEquals = { "s3:x-amz-storage-class" = c } }
    }])
  })
}

resource "aws_iam_policy" "restore" {
  name        = "rusticle-restore"
  description = "Reads backup data and thaws archived data. Can't write or delete."
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "List"
        Effect   = "Allow"
        Action   = ["s3:ListBucket"]
        Resource = concat(local.hot, local.cold)
      },
      {
        Sid      = "Read"
        Effect   = "Allow"
        Action   = ["s3:GetObject"]
        Resource = [for b in concat(local.hot, local.cold) : "${b}/*"]
      },
      {
        Sid      = "Thaw"
        Effect   = "Allow"
        Action   = ["s3:RestoreObject"]
        Resource = [for b in local.cold : "${b}/*"]
      },
    ]
  })
}

resource "aws_iam_user_policy_attachment" "backup" {
  user       = aws_iam_user.backup.name
  policy_arn = aws_iam_policy.backup.arn
}

resource "aws_iam_user_policy_attachment" "restore" {
  user       = aws_iam_user.restore.name
  policy_arn = aws_iam_policy.restore.arn
}

output "user_names" {
  description = "Names of the backup and restore users."
  value       = { backup = aws_iam_user.backup.name, restore = aws_iam_user.restore.name }
}

output "key_commands" {
  description = "Commands for creating and deleting the backup and restore keys, run with AWS admin credentials."
  value       = <<-EOT
    Create the backup key, then paste both values it prints into Rusticle:
      aws iam create-access-key --user-name ${aws_iam_user.backup.name}

    Create a restore key only when a restore needs one, and delete it when the restore ends:
      aws iam create-access-key --user-name ${aws_iam_user.restore.name}

    To delete a key, find its ID with the first command, then delete it with the second:
      aws iam list-access-keys --user-name ${aws_iam_user.backup.name}
      aws iam delete-access-key --user-name ${aws_iam_user.backup.name} --access-key-id <key ID>
      aws iam list-access-keys --user-name ${aws_iam_user.restore.name}
      aws iam delete-access-key --user-name ${aws_iam_user.restore.name} --access-key-id <key ID>
  EOT
}
