"""Match PlanExecuteConfig.return_target to the agy 1.6.6 release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_planreturn166 as generator


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class PlanReturn166(unittest.TestCase):
    def test_field_and_nested_message_match_the_release(self):
        production = snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        release = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        nested = "exa.cortex_pb.PlanExecuteConfig.ReturnTarget"
        self.assertEqual(current["messages"].keys() - previous["messages"].keys(), {nested})
        self.assertEqual(current["messages"][nested], release["messages"][nested])
        self.assertEqual(current["enums"], previous["enums"])
        plan = "exa.cortex_pb.PlanExecuteConfig"
        for name, message in previous["messages"].items():
            now = current["messages"][name]["fields"]
            self.assertEqual(now.keys() - message["fields"].keys(), {2} if name == plan else set(), name)
        self.assertEqual(current["messages"][plan]["fields"][2], release["messages"][plan]["fields"][2])
