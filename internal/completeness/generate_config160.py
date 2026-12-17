"""Add the executor and log-artifact configuration flags agy 1.6.0 saves."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.6.0-46f8a7a8ecf4/closure.protoset")
SNAPSHOT_HASH = "ae6c24fede126357599cb285568456ce8e1bdad46513bba7826ac76e787ef6b7"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield one(cortex.message_type, "CascadeExecutorConfig"), "field", "background_task_idle_nudge_gate_enabled"
    yield one(cortex.message_type, "LogArtifactsConfig"), "field", "hide_model_thinking"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
