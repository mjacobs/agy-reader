"""Verify the authenticated policy fields and restore the exact previous bundle."""
import gzip
import hashlib
import unittest

from test_generate_parentmsgs1410 import descriptor_pb2, REPO

if descriptor_pb2 is not None:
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
    import generate_policy1510 as generator


@unittest.skipIf(descriptor_pb2 is None, "google.protobuf is not installed")
class Policy1510(unittest.TestCase):
    def test_authenticated_delta_and_round_trip(self):
        production = gzip.decompress((REPO / "internal/completeness/schema.pb.gz").read_bytes())
        bundle = generate_messages1519.strip(generate_ide236.strip(generate_safety1523.strip(generate_scope1524.strip(generate_media1524.strip(generate_conversion1525.strip(generate_desktop2401.strip(generate_sources1532.strip(generate_config160.strip(generate_reads161.strip(generate_config162.strip(generate_media163.strip(generate_headless164.strip(generate_planreturn166.strip(descriptor_pb2.FileDescriptorSet.FromString(production)))))))))))))))
        bundle = generate_search1518.strip(bundle)
        bundle = generate_subagents1518.strip(bundle)
        bundle = generate_config1517.strip(bundle)
        bundle = generate_snapshot1515.strip(generate_steps1516.strip(bundle))
        result = generate_refs1511.strip(generate_features1513.strip(generate_config1514.strip(bundle)))
        production = result.SerializeToString(deterministic=True)
        source = descriptor_pb2.FileDescriptorSet.FromString(generator.SNAPSHOT.read_bytes())
        source.DiscardUnknownFields()
        target, original = (generator.policy(bundle) for bundle in (result, source))
        for name, _, _, present in generator.FIELDS:
            actual = generator.helpers.one(target.field, name)
            expected = generator.helpers.one(original.field, name)
            if present:
                self.assertEqual(target.oneof_decl[actual.oneof_index], original.oneof_decl[expected.oneof_index])
                expected.oneof_index = actual.oneof_index
            self.assertEqual(actual, expected)

        base = generator.strip(result)
        self.assertEqual(hashlib.sha256(base.SerializeToString(deterministic=True)).hexdigest(),
                         "f142a51963d6af1df06072e4c35d92be4a75dce1c545eeb421a7d4837b9483a2")
        self.assertEqual(generator.augment(base).SerializeToString(deterministic=True), production)
