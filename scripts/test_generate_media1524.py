"""Match the observed 1.5.24 Media intrinsic metadata declarations to the release schema."""
import hashlib
from pathlib import Path
import tempfile
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_media1524 as generator
    import generate_sources1532
    import generate_config160
    import generate_reads161
    import generate_config162
    import generate_media163
    import generate_headless164
    import generate_planreturn166


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Media1524(unittest.TestCase):
    def test_declarations_match_the_release(self):
        # The 1.5.32 overlay also extends Media, so compare against the schema before it.
        production = generate_sources1532.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))))))))
        current = snapshots.schema_model(production)
        stripped = generator.strip(generate_sources1532.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")))))))))
        previous = snapshots.schema_model(stripped)
        native = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))

        intrinsic = "exa.codeium_common_pb.MediaIntrinsicMetadata"
        self.assertIn(intrinsic, current["messages"])
        self.assertNotIn(intrinsic, previous["messages"])
        self.assertEqual(current["messages"][intrinsic], native["messages"][intrinsic])

        media = "exa.codeium_common_pb.Media"
        self.assertEqual(
            current["messages"][media]["fields"].keys() - previous["messages"][media]["fields"].keys(),
            {23},
        )
        self.assertEqual(current["messages"][media]["fields"][23], native["messages"][media]["fields"][23])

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
