# Example configuration: one repository for each storage class. Classes that no
# plan uses hold no data.
terraform {
  required_version = ">= 1.7"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "region" {
  description = "AWS region for all buckets, such as eu-north-1. There is no default."
  type        = string
  nullable    = false
}

variable "recovery_window_days" {
  description = "Days AWS keeps deleted or replaced versions so that an admin can bring them back."
  type        = number
  default     = 90
}

variable "bucket_names" {
  description = "Bucket names to use instead of the generated ones, by storage class, for example to adopt an existing repository."
  type        = map(object({ hot = string, cold = string }))
  default     = {}
  validation {
    condition     = alltrue([for k in keys(var.bucket_names) : contains(["GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"], k)])
    error_message = "bucket_names keys must be GLACIER_IR, GLACIER or DEEP_ARCHIVE."
  }
}

locals {
  project_tag = "rusticle"
}

provider "aws" {
  region = var.region
  # The budget counts what carries this tag.
  default_tags {
    tags = { Project = local.project_tag }
  }
}

data "aws_caller_identity" "current" {}

module "repository" {
  source   = "./modules/repository"
  for_each = toset(["GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"])

  storage_class        = each.key
  recovery_window_days = var.recovery_window_days
  # Bucket names are global, so the account ID keeps the generated ones unique.
  hot_bucket_name  = try(var.bucket_names[each.key].hot, "rusticle-${data.aws_caller_identity.current.account_id}-${replace(lower(each.key), "_", "-")}-hot")
  cold_bucket_name = try(var.bucket_names[each.key].cold, "rusticle-${data.aws_caller_identity.current.account_id}-${replace(lower(each.key), "_", "-")}-cold")
}

output "repositories" {
  description = "Hot and cold bucket names for each storage class."
  value       = { for class, m in module.repository : class => m.buckets }
}
