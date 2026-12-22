"""Add the parallel-tool and retained-skill limits agy 1.6.2 saves."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.6.2-d44ab3fb5911/closure.protoset")
SNAPSHOT_HASH = "c50f283c688e62d95cbd3f94d8b15a985cd6c60fdb58ddb63a9d4ba3973d2096"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield one(cortex.message_type, "CascadeExecutorConfig"), "field", "max_parallel_tools"
    yield one(cortex.message_type, "CheckpointConfig"), "field", "max_retained_skills"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
