"""Match the observed agy 1.5.32 source declarations to the release schema."""
import hashlib
from pathlib import Path
import tempfile
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_sources1532 as generator
    import generate_config160
    import generate_reads161
    import generate_config162
    import generate_media163
    import generate_headless164
    import generate_planreturn166


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Sources1532(unittest.TestCase):
    def test_declarations_match_the_release(self):
        production = generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")))))))
        current = snapshots.schema_model(production)
        stripped = generator.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))))))))
        previous = snapshots.schema_model(stripped)
        release = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))

        added = "exa.cortex_pb.SourceStep"
        self.assertEqual(current["messages"].keys() - previous["messages"].keys(), {added})
        self.assertEqual(previous["messages"].keys() - current["messages"].keys(), set())
        self.assertEqual(current["messages"][added], release["messages"][added])
        self.assertEqual(current["enums"], previous["enums"])

        fields = {"exa.cortex_pb.CortexStepMetadata": 40, "exa.codeium_common_pb.Media": 25}
        for name, message in previous["messages"].items():
            now = current["messages"][name]["fields"]
            new = {fields[name]} if name in fields else set()
            self.assertEqual(now.keys() - message["fields"].keys(), new, name)
            for number in new:
                self.assertEqual(now[number], release["messages"][name]["fields"][number])

        rebuilt = generator.augment(stripped)
        self.assertEqual(
            hashlib.sha256(rebuilt.SerializeToString(deterministic=True)).hexdigest(),
            hashlib.sha256(production.SerializeToString(deterministic=True)).hexdigest(),
        )
        with self.assertRaisesRegex(ValueError, "already|duplicate|exactly|pool"):
            generator.augment(production)
        with tempfile.TemporaryDirectory() as directory:
            tampered = Path(directory) / "tampered.protoset"
            tampered.write_bytes(generator.SNAPSHOT.read_bytes() + b"x")
            with self.assertRaisesRegex(ValueError, "snapshot hash"):
                generator.augment(stripped, tampered)
