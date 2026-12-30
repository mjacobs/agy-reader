"""Match the observed desktop 2.40.1 declarations to the desktop and CLI release schemas."""
import hashlib
from pathlib import Path
import tempfile
import unittest

from test_generate_parentmsgs1410 import REPO, descriptor_pb2

if descriptor_pb2 is not None:
    import agy_proto_snapshot as snapshots
    import generate_desktop2401 as generator
    import generate_sources1532
    import generate_config160
    import generate_reads161
    import generate_config162
    import generate_media163
    import generate_headless164
    import generate_planreturn166

CLI = REPO / "artifacts/proto-snapshots/agy-1.5.31-e7d3e36a732a/closure.protoset"


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Desktop2401(unittest.TestCase):
    def test_declarations_match_the_releases(self):
        production = generate_sources1532.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz"))))))))
        current = snapshots.schema_model(production)
        stripped = generator.strip(generate_sources1532.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(snapshots.load_set(REPO / "internal/completeness/schema.pb.gz")))))))))
        previous = snapshots.schema_model(stripped)
        desktop = snapshots.schema_model(snapshots.load_set(generator.SNAPSHOT))
        cli = snapshots.schema_model(snapshots.load_set(CLI))

        added = {"exa.browser_pb.WebviewBrowser", "exa.cortex.core.tools.AskQuestion",
                 "exa.cortex_pb.StepCompactionConfig"}
        self.assertEqual(current["messages"].keys() - previous["messages"].keys(), added)
        self.assertEqual(previous["messages"].keys() - current["messages"].keys(), set())
        for name in added:
            self.assertEqual(current["messages"][name], desktop["messages"][name])
        self.assertEqual(current["enums"].keys() - previous["enums"].keys(), {"exa.cortex_pb.ErrorEffect"})
        self.assertEqual(current["enums"]["exa.cortex_pb.ErrorEffect"], desktop["enums"]["exa.cortex_pb.ErrorEffect"])

        fields = {"exa.cortex_pb.CortexStepErrorMessage": 6, "exa.cortex_pb.CheckpointConfig": 38}
        for name, number in fields.items():
            now, before = current["messages"][name]["fields"], previous["messages"][name]["fields"]
            self.assertEqual(now.keys() - before.keys(), {number})
            self.assertEqual(now[number], desktop["messages"][name]["fields"][number])
            # agy 1.5.31 declares the same fields, so one overlay serves both.
            self.assertEqual(now[number], cli["messages"][name]["fields"][number])
        self.assertEqual(current["enums"]["exa.cortex_pb.ErrorEffect"], cli["enums"]["exa.cortex_pb.ErrorEffect"])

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
