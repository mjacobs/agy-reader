"""Add PlanExecuteConfig.return_target saved by agy 1.6.6 Orchestrator sessions."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.6.6-3684c5b1a287/closure.protoset")
SNAPSHOT_HASH = "1879a7b167022b7cf537e6b61aea7e90781a39d1b4f50eca4d486d5449607f3d"


def additions(bundle):
    plan = one(one(bundle.file, CORTEX_FILE).message_type, "PlanExecuteConfig")
    yield plan, "nested_type", "ReturnTarget"
    yield plan, "field", "return_target"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
