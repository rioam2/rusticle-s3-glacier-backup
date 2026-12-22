#!/bin/sh
# Checks the Terraform configuration without an AWS account: format, validate,
# and plan every storage class against a stand-in provider. Then does the same
# for the optional pipeline, and lints its example workflows. Needs Go.
# Usage: test-terraform.sh
set -eu

cd "$(dirname "$0")/../terraform"
terraform fmt -check -recursive
terraform init -backend=false -input=false >/dev/null
terraform init -backend=false -input=false -test-directory=tests/must-fail >/dev/null
terraform validate
terraform test

# These must fail with a known message, which expect_failures can't catch.
if out=$(terraform test -no-color -test-directory=tests/must-fail 2>&1); then
	echo "$out"; echo "tests/must-fail passed but must fail" >&2; exit 1
fi
echo "$out" | grep -q 'Resource terraform_data.storage_class_guard has lifecycle.prevent_destroy' ||
	{ echo "$out"; echo "changing a storage class wasn't blocked by the guard" >&2; exit 1; }

if out=$(terraform plan -no-color -input=false -lock=false 2>&1); then
	echo "planned without a region" >&2; exit 1
fi
echo "$out" | grep -q 'The root module input variable "region" is not set, and has no default' ||
	{ echo "$out"; echo "region must have no default" >&2; exit 1; }

cd pipeline
terraform init -backend=false -input=false -lockfile=readonly >/dev/null
terraform validate
terraform test
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 examples/*.yml
echo "ok"
