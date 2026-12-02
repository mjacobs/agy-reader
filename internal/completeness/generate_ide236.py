"""Retain the two persisted fields observed with Antigravity desktop 2.36.0."""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/ide-2.36.0-d76a6d8b8d79/cortex.protoset")
SNAPSHOT_HASH = "c33bb3fcdb0b3fe5ecc636c95838f59a6cebda14dee28c0c1448761f9dd6e725"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield one(cortex.message_type, "AntigravityBrowserToolConfig"), "field", "browser_subagent_webview_model"
    yield one(cortex.message_type, "CortexStepUserInput"), "field", "client_message_id"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
