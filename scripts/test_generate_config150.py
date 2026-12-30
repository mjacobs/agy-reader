"""Verify the exact authenticated config overlay and preserve historical definitions."""
import gzip
from pathlib import Path
import tempfile
import unittest
from test_generate_parentmsgs1410 import INPUTS, REPO, SNAPSHOTS, descriptor_pb2

if descriptor_pb2 is not None:
    import generate_config150 as generator

SOURCE = SNAPSHOTS / 'agy-1.5.0-b9043860a06a/closure.protoset'


@unittest.skipIf(descriptor_pb2 is None, 'google.protobuf is not installed')
class GenerateConfig150(unittest.TestCase):
    def test_exact_overlay_and_reproduction(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / 'schema.pb.gz'
            old, _ = generator.prior.generate(*INPUTS, output)
            result, first = generator.generate(*INPUTS, SOURCE, output)
            _, second = generator.generate(*INPUTS, SOURCE, output)
            self.assertEqual(first, second)
            import generate_config152
            import generate_tools153
            import generate_tools156
            import generate_config157
            import generate_planexecute157
            import generate_tools158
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
            augmented = generate_config152.augment(result)
            previous = Path(directory) / 'config152.gz'
            previous.write_bytes(gzip.compress(augmented.SerializeToString(deterministic=True), mtime=0))
            intermediate = Path(directory) / "tools153.gz"
            generate_tools153.generate(previous, intermediate)
            generate_tools156.generate(intermediate, output)
            current = descriptor_pb2.FileDescriptorSet.FromString(gzip.decompress(output.read_bytes()))
            rebuilt = current
            for overlay in (generate_config157, generate_planexecute157, generate_tools158,
                            generate_workflow159, generate_schedule1510, generate_policy1510, generate_refs1511,
                            generate_features1513, generate_config1514, generate_snapshot1515, generate_steps1516,
                            generate_config1517, generate_subagents1518, generate_search1518, generate_messages1519,
                            generate_ide236, generate_safety1523, generate_scope1524, generate_media1524, generate_conversion1525,
                            generate_desktop2401, generate_sources1532, generate_config160, generate_reads161,
                            generate_config162, generate_media163, generate_headless164, generate_planreturn166):
                rebuilt = overlay.augment(rebuilt)
            self.assertEqual(rebuilt.SerializeToString(deterministic=True), gzip.decompress(
                (REPO / 'internal/completeness/schema.pb.gz').read_bytes()))
            current_cortex = generator.one(current.file, generator.CORTEX_FILE)
            spec = generator.one(current_cortex.message_type, 'SubagentSpec')
            field = generator.one(spec.field, 'model_option')
            self.assertEqual((field.number, field.type, field.json_name), (12, field.TYPE_STRING, 'modelOption'))
            spec.field.remove(field)
            enum = generator.one(current_cortex.enum_type, 'ExecutorTerminationReason')
            enum.value.remove(generator.one(enum.value, 'EXECUTOR_TERMINATION_REASON_CHAINED'))
            self.assertEqual(current, augmented)
            source = descriptor_pb2.FileDescriptorSet.FromString(SOURCE.read_bytes())
            source.DiscardUnknownFields()
            target = generator.one(result.file, generator.CORTEX_FILE)
            current = generator.one(source.file, generator.CORTEX_FILE)
            for name in generator.MESSAGES:
                message = generator.one(target.message_type, name)
                self.assertEqual(message, generator.one(current.message_type, name))
                target.message_type.remove(message)
            for message_name, name, *_ in generator.FIELDS:
                message = generator.one(target.message_type, message_name)
                original = generator.one(current.message_type, message_name)
                field = generator.one(message.field, name)
                source_field = generator.one(original.field, name)
                if field.HasField('oneof_index'):
                    declaration = message.oneof_decl[field.oneof_index]
                    self.assertEqual(declaration, original.oneof_decl[source_field.oneof_index])
                    message.oneof_decl.remove(declaration)
                    field.oneof_index = source_field.oneof_index
                self.assertEqual(field, source_field)
                message.field.remove(field)
            self.assertEqual(result, old)

    def test_tampering_preserves_output(self):
        with tempfile.TemporaryDirectory() as directory:
            output, source = Path(directory) / 'output', Path(directory) / 'bad'
            output.write_bytes(b'existing')
            source.write_bytes(SOURCE.read_bytes() + b'tampered')
            with self.assertRaisesRegex(generator.GenerationError, 'snapshot hash'):
                generator.generate(*INPUTS, source, output)
            self.assertEqual(output.read_bytes(), b'existing')
            self.assertFalse(list(Path(directory).glob('.schema-*')))

    def test_refuses_input_as_output(self):
        for source in [*INPUTS, SOURCE, generator.helpers.DEFAULT_BASE]:
            with self.subTest(source=source):
                with self.assertRaisesRegex(generator.GenerationError, 'authenticated input'):
                    generator.generate(*INPUTS, SOURCE, source)
