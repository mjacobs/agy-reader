"""Add the document layers agy 1.6.3 and Antigravity desktop 2.43.0 save on page reads."""
from pathlib import Path

from generate_media1524 import COMMON_FILE
from generate_options145 import apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.6.3-a62a01d46bbc/closure.protoset")
SNAPSHOT_HASH = "c50f283c688e62d95cbd3f94d8b15a985cd6c60fdb58ddb63a9d4ba3973d2096"


def additions(bundle):
    common = one(bundle.file, COMMON_FILE)
    yield common, "enum_type", "DocumentContentLayer"
    yield one(common.message_type, "Media"), "field", "document_content_layers"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
