"""Match the observed 1.5.19 message and executor fields to their release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_config160
    import generate_reads161
    import generate_config162
    import generate_media163
    import generate_headless164
    import generate_planreturn166
    import generate_messages1519 as generator


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Messages1519(unittest.TestCase):
    def test_field_definitions_and_enum_match_the_release(self):
        production = generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")))))))
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        native = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        for name, additions in (("exa.cortex_pb.SourceMetadata", {4, 5, 6, 9}),
                                ("exa.cortex_pb.CascadeExecutorConfig", {28})):
            fields = current["messages"][name]["fields"]
            self.assertEqual(fields.keys() - previous["messages"][name]["fields"].keys(), additions)
            for number in additions:
                self.assertEqual(fields[number], native["messages"][name]["fields"][number])
        enum = "exa.cortex_pb.SourceMetadata.ContentKind"
        self.assertEqual(current["enums"][enum], native["enums"][enum])
        self.assertNotIn(enum, previous["enums"])
