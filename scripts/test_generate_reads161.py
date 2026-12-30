"""Match the observed 1.6.1 declarations to their release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_reads161 as generator
    import generate_config162
    import generate_media163
    import generate_headless164
    import generate_planreturn166


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Reads161(unittest.TestCase):
    def test_fields_and_layer_enum_match_the_release(self):
        production = generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")))))
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        release = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        self.assertEqual(current["messages"].keys(), previous["messages"].keys())
        additions = {
            "exa.cortex_pb.SubagentModelOptions": {3},
            "exa.codeium_common_pb.Media": {20, 21, 22},
        }
        for name, message in previous["messages"].items():
            now = current["messages"][name]["fields"]
            fields = additions.get(name, set())
            self.assertEqual(now.keys() - message["fields"].keys(), fields, name)
            for number in fields:
                self.assertEqual(now[number], release["messages"][name]["fields"][number])
        enum = "exa.codeium_common_pb.SpreadsheetContentLayer"
        self.assertEqual(current["enums"].keys() - previous["enums"].keys(), {enum})
        self.assertEqual(current["enums"][enum], release["enums"][enum])
