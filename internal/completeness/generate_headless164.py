"""Add the headless-run marker agy 1.6.4 saves on conversations started with agy -p."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.6.4-043f28fec0cb/closure.protoset")
SNAPSHOT_HASH = "95912c8aea5db0f8435d52162790c0b95a997db5589a845db3c6f7dc69b1e8bd"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield cortex, "enum_type", "CliInvocationMode"
    yield one(cortex.message_type, "SourceMetadata"), "field", "cli_invocation_mode"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
