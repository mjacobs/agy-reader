"""Match the observed 1.5.24 customization scope field to its release schema."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_scope1524 as generator


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Scope1524(unittest.TestCase):
    def test_field_definition_matches_the_release(self):
        production = snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        native = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        name = "exa.cortex_pb.LoadedCustomizations.LoadedCustomization"
        fields = current["messages"][name]["fields"]
        self.assertEqual(fields.keys() - previous["messages"][name]["fields"].keys(), {10})
        self.assertEqual(fields[10], native["messages"][name]["fields"][10])
        # The scope enum already existed; the new status values were not observed.
        enum = "exa.cortex_pb.CustomizationScope"
        self.assertEqual(current["enums"][enum], native["enums"][enum])
        status = name + ".Status"
        self.assertEqual(set(current["enums"][status]["values"]), {0, 1, 2, 3, 4})

    def test_raw_thinking_presence_matches_the_release(self):
        production = snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")
        current = snapshots.schema_model(production)
        previous = snapshots.schema_model(generator.strip(production))
        native = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        for name, number in (("exa.cortex_pb.CortexStepPlannerResponse", 16),
                             ("exa.chat_pb.ChatMessagePrompt", 17)):
            self.assertEqual(current["messages"][name]["fields"][number],
                             native["messages"][name]["fields"][number])
            self.assertNotEqual(previous["messages"][name]["fields"][number],
                                native["messages"][name]["fields"][number])
