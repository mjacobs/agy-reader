"""Read message origins and executor idle nudges observed in agy 1.5.19."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.5.19-1030610322de/closure.protoset")
SNAPSHOT_HASH = "3db8740e96a93274a5d50bf584e8e4c73f51fa4b0ea50e0f01fd69c934dd5fdc"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    origin = one(cortex.message_type, "SourceMetadata")
    yield origin, "enum_type", "ContentKind"
    for field in ("conversation_id", "step_index", "root_conversation_id", "content_kind"):
        yield origin, "field", field
    executor = one(cortex.message_type, "CascadeExecutorConfig")
    yield executor, "field", "background_task_idle_nudge_seconds"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
