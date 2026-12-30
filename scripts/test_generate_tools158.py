"""Authenticate the exact DefineSubagent delta and preserve historical definitions."""
import gzip
import hashlib
from pathlib import Path
import tempfile
import unittest

from test_generate_parentmsgs1410 import descriptor_pb2, REPO

if descriptor_pb2 is not None:
    import generate_tools158 as generator
    import generate_workflow159
    import generate_schedule1510
    import generate_config1514
    import generate_snapshot1515
    import generate_steps1516
    import generate_config1517
    import generate_subagents1518
    import generate_search1518
    import generate_ide236
    import generate_safety1523
    import generate_scope1524
    import generate_media1524
    import generate_conversion1525
    import generate_desktop2401
    import generate_sources1532
    import generate_config160
    import generate_reads161
    import generate_config162
    import generate_media163
    import generate_headless164
    import generate_planreturn166
    import generate_messages1519
    import generate_features1513
    import generate_refs1511
    import generate_policy1510


@unittest.skipIf(descriptor_pb2 is None, 'google.protobuf is not installed')
class Tools158(unittest.TestCase):
    def production(self):
        bundle = descriptor_pb2.FileDescriptorSet.FromString(gzip.decompress(
            (REPO / 'internal/completeness/schema.pb.gz').read_bytes()))
        bundle = generate_messages1519.strip(generate_ide236.strip(generate_safety1523.strip(generate_scope1524.strip(generate_media1524.strip(generate_conversion1525.strip(generate_desktop2401.strip(generate_sources1532.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(bundle))))))))))))))
        bundle = generate_search1518.strip(bundle)
        bundle = generate_config1517.strip(generate_subagents1518.strip(bundle))
        bundle = generate_snapshot1515.strip(generate_steps1516.strip(bundle))
        return generate_workflow159.strip(generate_schedule1510.strip(generate_policy1510.strip(generate_refs1511.strip(generate_features1513.strip(generate_config1514.strip(bundle))))))

    def base(self):
        result = generator.strip(self.production())
        self.assertEqual(hashlib.sha256(result.SerializeToString(deterministic=True)).hexdigest(), generator.BASE_HASH)
        return result

    def test_exact_authenticated_delta(self):
        base = self.base()
        result = generator.augment(base)
        self.assertEqual(result, self.production())
        target = generator.helpers.one(generator.helpers.one(result.file, generator.TOOLS_FILE).message_type, 'DefineSubagent')
        source = descriptor_pb2.FileDescriptorSet.FromString(generator.SNAPSHOT.read_bytes())
        source.DiscardUnknownFields()
        original = generator.helpers.one(generator.helpers.one(source.file, generator.TOOLS_FILE).message_type, target.name)
        for name in ['description', 'agent_config']:
            self.assertEqual(generator.helpers.one(target.field, name), generator.helpers.one(original.field, name))
        self.assertEqual([f.number for f in target.field], [1, 2, 3, 4, 5])
        target_file = generator.helpers.one(result.file, generator.TOOLS_FILE)
        self.assertEqual(generator.helpers.one(target_file.message_type, 'McpTool'), generator.helpers.one(generator.helpers.one(source.file, generator.TOOLS_FILE).message_type, 'McpTool'))
        self.assertEqual(generator.strip(result), base)
        with self.assertRaisesRegex(ValueError, 'already declared'):
            generator.augment(self.production())

    def test_generation_and_tampering(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            previous, output = root / 'previous.gz', root / 'output.gz'
            previous.write_bytes(gzip.compress(self.base().SerializeToString(deterministic=True), compresslevel=1, mtime=42))
            generator.generate(previous, output)
            self.assertEqual(gzip.decompress(output.read_bytes()), self.production().SerializeToString(deterministic=True))
            saved = output.read_bytes()
            previous.write_bytes(gzip.compress(b'changed'))
            with self.assertRaisesRegex(ValueError, 'base hash'):
                generator.generate(previous, output)
            self.assertEqual(output.read_bytes(), saved)
            bad = root / 'bad.protoset'
            bad.write_bytes(generator.SNAPSHOT.read_bytes() + b'changed')
            with self.assertRaisesRegex(ValueError, 'snapshot hash'):
                generator.augment(self.base(), bad)
            self.assertEqual(output.read_bytes(), saved)
            self.assertFalse(list(root.glob('.schema-*')))
        with self.assertRaisesRegex(ValueError, 'authenticated input'):
            generator.generate(generator.SNAPSHOT, generator.SNAPSHOT)
