"""Match the limits agy 1.6.2 saves to its release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_config162 as generator
    import generate_media163
    import generate_headless164
    import generate_planreturn166


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Config162(unittest.TestCase):
    def test_limits_match_the_release(self):
        production = generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))))
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        release = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        self.assertEqual(current["messages"].keys(), previous["messages"].keys())
        self.assertEqual(current["enums"], previous["enums"])
        additions = {
            "exa.cortex_pb.CascadeExecutorConfig": {30},
            "exa.cortex_pb.CheckpointConfig": {40},
        }
        for name, message in previous["messages"].items():
            now = current["messages"][name]["fields"]
            fields = additions.get(name, set())
            self.assertEqual(now.keys() - message["fields"].keys(), fields, name)
            for number in fields:
                self.assertEqual(now[number], release["messages"][name]["fields"][number])
