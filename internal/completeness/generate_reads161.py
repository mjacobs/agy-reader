"""Qualify subagent descriptions and spreadsheet reads saved by agy 1.6.1."""
from pathlib import Path

from generate_media1524 import COMMON_FILE
from generate_options145 import CORTEX_FILE, apply_additions, one, remove_additions

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.6.1-93a2c733b736/closure.protoset")
SNAPSHOT_HASH = "c1ff32e1a3bf59a121af6976dede44a55756a334b55432dcdbd3ac7d166050bf"


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    yield one(cortex.message_type, "SubagentModelOptions"), "field", "description"
    common = one(bundle.file, COMMON_FILE)
    yield common, "enum_type", "SpreadsheetContentLayer"
    media = one(common.message_type, "Media")
    for name in ("sheet_index", "visible_cells", "spreadsheet_content_layers"):
        yield media, "field", name


def augment(base, snapshot=SNAPSHOT):
    return apply_additions(base, snapshot, SNAPSHOT_HASH, additions)


def strip(bundle):
    return remove_additions(bundle, additions)
