"""Match the safety signal declarations to the agy 1.5.23 release descriptors."""
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_safety1523 as generator


def signals(file_set):
    files = {f.name: f for f in file_set.file}
    response = [m for m in files[generator.PREDICTION_FILE].message_type
                if m.name == "GenerateContentResponse"][0]
    metadata = [m for m in response.nested_type if m.name == "Metadata"][0]
    return response, metadata, [m for m in metadata.nested_type if m.name == "SafetySignals"][0]


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Safety1523(unittest.TestCase):
    def test_signals_and_extension_match_the_release(self):
        production = snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")
        # The generator copies declarations without unrecognized option bytes.
        native = snapshots.load_set(generator.SNAPSHOT)
        native.DiscardUnknownFields()

        response, metadata, current = signals(production)
        self.assertEqual(current, signals(native)[2])
        self.assertEqual((list(response.field), list(metadata.field)), ([], []))
        self.assertEqual([m.name for m in response.nested_type], ["Metadata"])
        self.assertEqual([m.name for m in metadata.nested_type], ["SafetySignals"])
        files = {f.name: f for f in production.file}
        self.assertEqual(files[generator.EXTENSION_FILE],
                         {f.name: f for f in native.file}[generator.EXTENSION_FILE])

        previous = generator.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))
        self.assertEqual({f.name for f in production.file} - {f.name for f in previous.file},
                         {generator.PREDICTION_FILE, generator.EXTENSION_FILE})
