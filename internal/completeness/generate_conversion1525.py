"""Add the trajectory conversion setting agy 1.5.25 saves in executor metadata."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.5.25-f3eb9b40b736/closure.protoset")
SNAPSHOT_HASH = "156709b873e2a941f039bcd3f6047a490a33b53a7f5fcccbe8631d513bb01efb"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield one(cortex.message_type, "TrajectoryConversionConfig"), "field", "require_user_turn_before_context_role"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
