# Sourced by the checks that need the S3 test server. They set $here (this
# folder) and $work (a temporary folder), and stop the process in $server.
# shellcheck shell=bash

start_test_server() { # sets $server and $endpoint
	local port end
	python3 -m venv "$work/venv"
	"$work/venv/bin/pip" install -q --disable-pip-version-check --require-hashes --no-deps -r "$here/s3-test-server.txt"
	port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
	endpoint=http://127.0.0.1:$port
	"$work/venv/bin/python" "$here/s3-test-server.py" -p "$port" >"$work/server.log" 2>&1 &
	server=$!
	end=$((SECONDS + 30))
	until curl -fs "$endpoint/moto-api/" >/dev/null; do
		[ $SECONDS -lt $end ] || { tail "$work/server.log"; echo "the test server didn't start" >&2; exit 1; }
		sleep 0.2
	done
}

use_test_server() { # <Terraform folder>: points its AWS provider at the test server
	# Every service the configuration uses must be listed, or Terraform reaches real AWS.
	cat >"$1/test_server_override.tf" <<-END
		provider "aws" {
		  access_key                  = "test"
		  secret_key                  = "test"
		  skip_credentials_validation = true
		  skip_metadata_api_check     = true
		  s3_use_path_style           = true
		  endpoints {
		    budgets    = "$endpoint"
		    cloudwatch = "$endpoint"
		    iam        = "$endpoint"
		    s3         = "$endpoint"
		    s3control  = "${endpoint/127.0.0.1/localhost}" # gets the account ID as a subdomain, which an IP address can't have
		    sns        = "$endpoint"
		    sqs        = "$endpoint"
		    sts        = "$endpoint"
		  }
		}
	END
}

copy_terraform() { # <new folder>: Rusticle's Terraform, set to use the test server
	mkdir "$1"
	(cd "$here/../terraform" && tar -cf - --exclude .terraform --exclude 'terraform.tfstate*' --exclude tests .) | tar -xf - -C "$1"
	use_test_server "$1"
	# moto can't read a budget's subscribers back, so Terraform would wait forever.
	cat >"$1/no_budget_override.tf" <<-END
		resource "aws_budgets_budget" "monthly" {
		  count = 0
		}
	END
}
