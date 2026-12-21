# Must fail: the guard refuses to be replaced. prevent_destroy errors can't be
# caught by expect_failures, so scripts/test-terraform.sh checks the message.
mock_provider "aws" {}

variables {
  hot_bucket_name  = "example-hot"
  cold_bucket_name = "example-cold"
}

run "create_an_instant_retrieval_repository" {
  module { source = "./modules/repository" }
  variables { storage_class = "GLACIER_IR" }
}

run "change_it_to_flexible_retrieval" {
  command = plan
  module { source = "./modules/repository" }
  variables { storage_class = "GLACIER" }
}
