"""Match the document layer declarations to the 1.6.3 release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_media163 as generator
    import generate_headless164
    import generate_planreturn166


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Media163(unittest.TestCase):
    def test_field_and_enum_match_the_release(self):
        production = generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")))
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        release = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        self.assertEqual(current["messages"].keys(), previous["messages"].keys())
        media = "exa.codeium_common_pb.Media"
        for name, message in previous["messages"].items():
            now = current["messages"][name]["fields"]
            self.assertEqual(now.keys() - message["fields"].keys(), {19} if name == media else set(), name)
        self.assertEqual(current["messages"][media]["fields"][19], release["messages"][media]["fields"][19])
        enum = "exa.codeium_common_pb.DocumentContentLayer"
        self.assertEqual(current["enums"].keys() - previous["enums"].keys(), {enum})
        self.assertEqual(current["enums"][enum], release["enums"][enum])
