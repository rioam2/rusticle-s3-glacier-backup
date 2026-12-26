# Copy to terraform/backend.tf to keep the state in S3 instead of on your
# computer. The bucket name holds your account ID, so it is given to
# "terraform init" instead of being written here.
terraform {
  required_version = ">= 1.10" # the first version with use_lockfile
  backend "s3" {
    key          = "rusticle.tfstate"
    encrypt      = true
    use_lockfile = true
  }
}
