"""Add the image intrinsic metadata recorded by agy 1.5.24."""
from generate_options145 import apply_additions, one, remove_additions
from generate_scope1524 import SNAPSHOT, SNAPSHOT_HASH

COMMON_FILE = "third_party/jetski/codeium_common_pb/codeium_common.proto"


def additions(bundle):
    common = one(bundle.file, COMMON_FILE)
    yield common, "message_type", "MediaIntrinsicMetadata"
    yield one(common.message_type, "Media"), "field", "intrinsic_metadata"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
