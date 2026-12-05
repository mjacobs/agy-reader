"""Read the customization scope and raw-thinking presence agy 1.5.24 saves."""
from pathlib import Path

from google.protobuf import descriptor_pb2

from generate_options145 import CORTEX_FILE, apply_additions, load_pool, one, remove_additions, require

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.5.24-4ac9bb6eb481/closure.protoset")
SNAPSHOT_HASH = "9c7e474e3107949ee99292d9713db7bfeb84e6205078adf7b3044875db7ed023"
CHAT_FILE = "third_party/jetski/chat_pb/chat.proto"
# agy 1.5.24 made both raw-thinking strings proto3 optional, so an explicitly
# empty value is saved and presented. Without presence it would decode as absent.
PRESENCE = ((CORTEX_FILE, "CortexStepPlannerResponse", "raw_thinking"),
            (CHAT_FILE, "ChatMessagePrompt", "raw_thinking"))


def additions(bundle):
    cortex = one(bundle.file, CORTEX_FILE)
    loaded = one(cortex.message_type, "LoadedCustomizations")
    yield one(loaded.nested_type, "LoadedCustomization"), "field", "customization_scope"


def augment(base, snapshot=SNAPSHOT):
    result = apply_additions(base, snapshot, SNAPSHOT_HASH, additions)
    source = descriptor_pb2.FileDescriptorSet.FromString(snapshot.read_bytes())
    for file_name, message_name, field_name in PRESENCE:
        message, latest = (one(one(b.file, file_name).message_type, message_name) for b in (result, source))
        target, field = one(message.field, field_name), one(latest.field, field_name)
        require(field.proto3_optional and target.type == field.type and target.number == field.number
                and not target.proto3_optional and not target.HasField("oneof_index"),
                f"incompatible presence change: {message_name}.{field_name}")
        target.proto3_optional = True
        target.oneof_index = len(message.oneof_decl)
        message.oneof_decl.add().CopyFrom(latest.oneof_decl[field.oneof_index])
    load_pool(result)
    return result


def strip(bundle):
    for file_name, message_name, field_name in PRESENCE:
        message = one(one(bundle.file, file_name).message_type, message_name)
        field = one(message.field, field_name)
        del message.oneof_decl[field.oneof_index]
        field.ClearField("proto3_optional")
        field.ClearField("oneof_index")
    return remove_additions(bundle, additions)
