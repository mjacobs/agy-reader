"""Add the question, browser, error and compaction records Antigravity desktop 2.40.1 saves.

agy 1.5.31 saves the same error effect. Its closure declares it identically.
"""
from pathlib import Path

from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/ide-2.40.1-e5c07aebcdc2/closure.protoset")
SNAPSHOT_HASH = "7cdee9c87fd702181851ba89f6b345d6406e6e66f662c9f8133a3fa5aefad498"
TOOLS_FILE = "third_party/jetski/cortex/core/tools_pb/tools.proto"
WEBVIEW_FILE = "third_party/jetski/browser_pb/webview_browser.proto"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield bundle, "file", WEBVIEW_FILE
    yield one(bundle.file, TOOLS_FILE), "message_type", "AskQuestion"
    yield cortex, "enum_type", "ErrorEffect"
    yield one(cortex.message_type, "CortexStepErrorMessage"), "field", "effect"
    yield cortex, "message_type", "StepCompactionConfig"
    yield one(cortex.message_type, "CheckpointConfig"), "field", "step_compaction_config"


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
