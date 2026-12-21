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
