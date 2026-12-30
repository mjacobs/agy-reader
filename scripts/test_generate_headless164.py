"""Match the headless-run marker to the agy 1.6.4 release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_headless164 as generator
    import generate_planreturn166


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Headless164(unittest.TestCase):
    def test_field_and_enum_match_the_release(self):
        production = generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        release = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        self.assertEqual(current["messages"].keys(), previous["messages"].keys())
        origin = "exa.cortex_pb.SourceMetadata"
        for name, message in previous["messages"].items():
            now = current["messages"][name]["fields"]
            self.assertEqual(now.keys() - message["fields"].keys(), {11} if name == origin else set(), name)
        self.assertEqual(current["messages"][origin]["fields"][11], release["messages"][origin]["fields"][11])
        enum = "exa.cortex_pb.CliInvocationMode"
        self.assertEqual(current["enums"].keys() - previous["enums"].keys(), {enum})
        self.assertEqual(current["enums"][enum], release["enums"][enum])
