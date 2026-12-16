"""Add the source step references and saved media locations agy 1.5.32 stores.

Media.source_uri was declared by earlier releases, but agy 1.5.32 is the first
release seen to fill it in.
"""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.5.32-810cd9232454/closure.protoset")
SNAPSHOT_HASH = "e5bdec123003a353ff7af93d2a9c2f8e791cb9b39a9fc8775f458d19a41f9997"
COMMON_FILE = "third_party/jetski/codeium_common_pb/codeium_common.proto"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield cortex, "message_type", "SourceStep"
    yield one(cortex.message_type, "CortexStepMetadata"), "field", "source_steps"
    yield one(one(bundle.file, COMMON_FILE).message_type, "Media"), "field", "source_uri"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
