"""Runs moto as Rusticle's S3 test server and stand-in AWS endpoint.

docs/research/s3-test-server.md explains the choice and each change below.
Usage: s3-test-server.py -p <port>
"""

import sys

import moto.server as server
from moto.core.authorization import ActionAuthenticatorMixin
from moto.iam.access_control import IAMRequestBase

CHECKSUMS = ("CRC32C", "CRC32", "CRC64NVME", "SHA1", "SHA256")


class App(server.DomainDispatcherApplication):
    def __call__(self, environ, start_response):
        # AWS accepts an Object Lock upload whose only checksum is an
        # x-amz-checksum-<algorithm> header, which is what rustic sends. moto
        # also wants x-amz-sdk-checksum-algorithm. Uploads without any checksum
        # are still refused.
        for algorithm in CHECKSUMS:
            if "HTTP_X_AMZ_CHECKSUM_" + algorithm in environ:
                environ.setdefault("HTTP_X_AMZ_SDK_CHECKSUM_ALGORITHM", algorithm)
        return super().__call__(environ, start_response)


server.DomainDispatcherApplication = App
# moto miscalculates the signature of some valid rustic listings. The key still
# decides which user's policies apply.
IAMRequestBase.check_signature = lambda self: None
# moto can't match SNS topics or CloudWatch action names against a policy, so
# only S3 requests are checked. Policy simulation covers the rest.
ActionAuthenticatorMixin._authenticate_and_authorize_normal_action = lambda self, resource="*": None

server.main(sys.argv[1:])
