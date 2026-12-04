"""Retain the model safety signals agy 1.5.23 persisted on planner responses.

agy stores them in Step.custom_extensions as the exa.cortex_pb.safety_signals
extension (field 113), and the daemon presents them in both full and ordinary
RPC JSON under "[exa.cortex_pb.safety_signals]". Neither declaration is in the
trajectory closure, so they come from the binary's complete descriptor set.

Only the extension file and the self-contained SafetySignals message are added.
GenerateContentResponse and its Metadata are kept as empty namespaces: their
other fields are unreachable from a trajectory and stay undeclared.
"""
from pathlib import Path

from google.protobuf import descriptor_pb2

from generate_options145 import GenerationError, load_pool, one, require

SNAPSHOT = (Path(__file__).resolve().parents[2] /
            "artifacts/proto-snapshots/agy-1.5.23-df8abb2cbdec/all-extracted.protoset")
SNAPSHOT_HASH = "4ef4ff3f8105d97059c84eb6d647e88ecc94e0edd5bc13fb027c87ea61502b21"
PREDICTION_FILE = "google/internal/cloud/code/v1internal/prediction_service.proto"
EXTENSION_FILE = "third_party/jetski/cortex/modelapi/proto/safety_signals_extension.proto"
CUSTOM_FILE = "third_party/jetski/cortex_pb/custom_extensions.proto"
SIGNALS = ".google.internal.cloud.code.v1internal.GenerateContentResponse.Metadata.SafetySignals"


def _references(message):
    for field in message.field:
        if field.type_name:
            yield field.type_name
    for nested in message.nested_type:
        yield from _references(nested)


def _source(snapshot):
    import hashlib

    raw = Path(snapshot).read_bytes()
    require(hashlib.sha256(raw).hexdigest() == SNAPSHOT_HASH, "snapshot hash mismatch")
    source = descriptor_pb2.FileDescriptorSet.FromString(raw)
    source.DiscardUnknownFields()
    return source


def augment(base, snapshot=SNAPSHOT):
    source = _source(snapshot)
    result = descriptor_pb2.FileDescriptorSet()
    result.CopyFrom(base)
    names = {f.name for f in result.file}
    require(PREDICTION_FILE not in names and EXTENSION_FILE not in names,
            "safety signal declarations already present")
    custom = one(one(result.file, CUSTOM_FILE).message_type, "CustomExtensions")
    require(any(r.start <= 113 < r.end for r in custom.extension_range),
            "CustomExtensions does not accept extension 113")

    prediction = one(source.file, PREDICTION_FILE)
    response = one(prediction.message_type, "GenerateContentResponse")
    signals = one(one(response.nested_type, "Metadata").nested_type, "SafetySignals")
    require(all(name.startswith(SIGNALS + ".") for name in _references(signals)),
            "SafetySignals refers to a type outside itself")
    require(not signals.extension and not signals.extension_range,
            "SafetySignals declares extensions")

    extension = one(source.file, EXTENSION_FILE)
    require(list(extension.dependency) == [PREDICTION_FILE, CUSTOM_FILE] and
            not extension.message_type and not extension.enum_type and
            not extension.service and len(extension.extension) == 1,
            "unexpected safety signal extension file")
    field = extension.extension[0]
    require((field.name, field.number, field.extendee, field.type, field.type_name) ==
            ("safety_signals", 113, ".exa.cortex_pb.CustomExtensions",
             descriptor_pb2.FieldDescriptorProto.TYPE_MESSAGE, SIGNALS),
            "unexpected safety signal extension")

    namespace = result.file.add()
    namespace.name = PREDICTION_FILE
    namespace.package = prediction.package
    namespace.syntax = prediction.syntax
    if prediction.HasField("edition"):
        namespace.edition = prediction.edition
    namespace.options.CopyFrom(prediction.options)
    outer = namespace.message_type.add(name="GenerateContentResponse")
    outer.nested_type.add(name="Metadata").nested_type.add().CopyFrom(signals)
    result.file.add().CopyFrom(extension)
    load_pool(result)
    return result


def strip(bundle):
    for name in (EXTENSION_FILE, PREDICTION_FILE):
        bundle.file.remove(one(bundle.file, name))
    return bundle


__all__ = ["GenerationError", "augment", "strip"]
