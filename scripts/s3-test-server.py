"""Runs moto as Rusticle's S3 test server and stand-in AWS endpoint.

docs/research/s3-test-server.md explains the choice and each change below.
Usage: s3-test-server.py -p <port>
"""

import datetime
import io
import sys
from urllib.parse import unquote

import moto.server as server
from moto.core.authorization import ActionAuthenticatorMixin
from moto.iam.access_control import IAMPolicyStatement, IAMRequestBase, PermissionResult
from moto.s3 import responses
from moto.s3.exceptions import MissingKey
from moto.s3.models import FakeDeleteMarker, FakeKey, S3Backend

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


# moto ignores NotResource and lets such a statement permit everything, even a
# Deny. AWS applies it to every resource it doesn't name.
is_action_permitted = IAMPolicyStatement.is_action_permitted


def with_not_resource(self, action, resource="*", *args):
    if "NotResource" in self._statement:
        if self._check_element_matches("NotResource", resource):
            return PermissionResult.NEUTRAL
        self._statement = {**self._statement, "Resource": "*"}
    return is_action_permitted(self, action, resource, *args)


IAMPolicyStatement.is_action_permitted = with_not_resource
# moto can't match SNS topics or CloudWatch action names against a policy, so
# only S3 requests are checked. Policy simulation covers the rest.
ActionAuthenticatorMixin._authenticate_and_authorize_normal_action = lambda self, resource="*": None
# moto checks PutObjectRetention as if it were PutObject, and fails with status
# 500 when the object doesn't exist. AWS checks its own action, then answers 404.
responses.ACTION_MAP["KEY"]["PUT"]["retention"] = "PutObjectRetention"
put_object_retention = S3Backend.put_object_retention


def put_retention(self, bucket_name, key_name, version_id, retention):
    if self.get_object(bucket_name, key_name, version_id=version_id) is None:
        raise MissingKey(key=key_name)
    put_object_retention(self, bucket_name, key_name, version_id, retention)


S3Backend.put_object_retention = put_retention


def serialized(self, result, original=responses.S3Response.serialized):
    # AWS adds thaw status to a listing that asks for it; moto ignores the
    # request. Like HeadObject, each listing counts as reading the status.
    if self.headers.get("x-amz-optional-object-attributes") == "RestoreStatus":
        for item in result.result.get("Contents", []):
            key = self.backend.get_object(self.bucket_name, unquote(item["Key"]))
            if key._expiry is None or key._expiry < datetime.datetime.now(key._expiry.tzinfo):
                continue
            if key.status == "RESTORED":
                item["RestoreStatus"] = {"IsRestoreInProgress": False, "RestoreExpiryDate": key._expiry}
            else:
                item["RestoreStatus"] = {"IsRestoreInProgress": True}
    return original(self, result)


responses.S3Response.serialized = serialized


# To list versions, moto copies every version with its contents and never frees
# the copies, which runs out of memory. A listing doesn't use the contents.
def listed_marker(self, memo):
    marker = object.__new__(FakeDeleteMarker)  # moto keeps track of those made the usual way
    marker.__dict__.update(self.__dict__)
    return marker


def listed_key(self, memo):
    self.etag  # moto works this out from the contents once, then keeps it
    key = object.__new__(FakeKey)
    key.__dict__.update(self.__dict__, _value_buffer=io.BytesIO(), multipart=None, disposed=True)
    return key


FakeDeleteMarker.__deepcopy__ = listed_marker
FakeKey.__deepcopy__ = listed_key

server.main(sys.argv[1:])
