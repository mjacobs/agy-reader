"""Match the observed 1.5.25 trajectory conversion declaration to the release schema."""
import hashlib
from pathlib import Path
import tempfile
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_conversion1525 as generator


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Conversion1525(unittest.TestCase):
    def test_declarations_match_the_release(self):
        production = snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")
        current = snapshots.schema_model(production)
        stripped = generator.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))
        previous = snapshots.schema_model(stripped)
        native = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))

        conversion = "exa.cortex_pb.TrajectoryConversionConfig"
        self.assertEqual(
            current["messages"][conversion]["fields"].keys() - previous["messages"][conversion]["fields"].keys(),
            {24},
        )
        self.assertEqual(current["messages"][conversion]["fields"][24], native["messages"][conversion]["fields"][24])
        self.assertEqual(current["messages"].keys(), previous["messages"].keys())

        rebuilt = generator.augment(stripped)
        self.assertEqual(
            hashlib.sha256(rebuilt.SerializeToString(deterministic=True)).hexdigest(),
            hashlib.sha256(production.SerializeToString(deterministic=True)).hexdigest(),
        )
        with self.assertRaisesRegex(ValueError, "already"):
            generator.augment(production)
        with tempfile.TemporaryDirectory() as directory:
            tampered = Path(directory) / "tampered.protoset"
            tampered.write_bytes(generator.SNAPSHOT.read_bytes() + b"x")
            with self.assertRaisesRegex(ValueError, "snapshot hash"):
                generator.augment(stripped, tampered)
