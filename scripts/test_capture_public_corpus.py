#!/usr/bin/env python3
"""Offline unit tests for scripts/capture_public_corpus.py."""

from __future__ import annotations

import json
import os
import shutil
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import capture_public_corpus as cpc  # noqa: E402


class TestScrubber(unittest.TestCase):
    def test_uuid_and_path_normalization_consistent_across_pair(self) -> None:
        raw_cid = "aaaaaaaa-1111-4222-8333-444444444444"
        raw_tid = "bbbbbbbb-1111-4222-8333-444444444444"
        full = {
            "cascadeId": raw_cid,
            "trajectoryId": raw_tid,
            "metadata": {
                "projectId": "secret-cloud-proj",
                "mendelExperimentIds": ["12345", "67890"],
                "accountEmail": "person@corp.example",
                "hostname": "dev-laptop.tail1234.ts.net",
            },
            "steps": [
                {
                    "type": "CORTEX_STEP_TYPE_READ_FILE",
                    "metadata": {
                        "toolCall": {
                            "argumentsJson": json.dumps(
                                {
                                    "Path": "/tmp/agy-cleanroom-abc123/workspace/hello.go",
                                    "Trace": raw_tid,
                                    "Home": "/home/alice/notes.txt",
                                }
                            )
                        }
                    },
                    "text": "See /home/alice and /Users/bob and 100.64.0.9 and 192.168.1.42",
                }
            ],
        }
        default = {
            "cascadeId": raw_cid,
            "trajectoryId": raw_tid,
            "steps": [
                {
                    "type": "CORTEX_STEP_TYPE_READ_FILE",
                    "text": "See /tmp/agy-cleanroom-abc123/workspace/hello.go",
                }
            ],
        }
        scrubber = cpc.Scrubber(id_start=1)
        s_full, s_def = scrubber.scrub_pair(full, default)

        self.assertEqual(s_full["cascadeId"], "10000000-0000-4000-8000-000000000001")
        self.assertEqual(s_def["cascadeId"], "10000000-0000-4000-8000-000000000001")
        self.assertEqual(s_full["trajectoryId"], "10000000-0000-4000-8000-000000000002")
        self.assertEqual(s_def["trajectoryId"], "10000000-0000-4000-8000-000000000002")
        self.assertEqual(s_full["metadata"]["projectId"], "fixture-project")
        self.assertNotIn("mendelExperimentIds", s_full["metadata"])
        self.assertEqual(s_full["metadata"]["accountEmail"], "fixture@example.com")
        self.assertEqual(s_full["metadata"]["hostname"], "fixture-host")

        args = json.loads(s_full["steps"][0]["metadata"]["toolCall"]["argumentsJson"])
        self.assertEqual(args["Path"], "/workspace/fixture/hello.go")
        self.assertEqual(args["Trace"], "10000000-0000-4000-8000-000000000002")
        self.assertEqual(args["Home"], "/home/fixture/notes.txt")
        self.assertEqual(s_def["steps"][0]["text"], "See /workspace/fixture/hello.go")
        self.assertNotIn("alice", json.dumps(s_full))
        self.assertNotIn("bob", json.dumps(s_full))
        self.assertNotIn("100.64.0.9", json.dumps(s_full))
        self.assertNotIn("192.168.1.42", json.dumps(s_full))
        self.assertEqual(cpc.check_privacy_json(s_full, label="full"), [])
        self.assertEqual(cpc.check_privacy_json(s_def, label="default"), [])

    def test_scrub_redacts_secrets_and_preserves_example_emails(self) -> None:
        scrubber = cpc.Scrubber()
        out = scrubber.scrub_string(
            "ok alice@example.com bad bob@realcompany.io "
            "key=sk-" + ("a" * 24) + " doc=198.51.100.5 lan=172.16.0.2 "
            "host=box.internal"
        )
        self.assertIn("alice@example.com", out)
        self.assertNotIn("bob@realcompany.io", out)
        self.assertIn("fixture@example.com", out)
        self.assertNotIn("sk-" + ("a" * 24), out)
        self.assertIn("198.51.100.5", out)
        self.assertNotIn("172.16.0.2", out)
        self.assertNotIn("box.internal", out)

    def test_preserves_sandbox_word_and_arguments_json_order(self) -> None:
        with mock.patch.object(cpc.socket, "gethostname", return_value="sandbox"):
            scrubber = cpc.Scrubber()
            self.assertEqual(scrubber.scrub_string("Ran in the sandbox"), "Ran in the sandbox")
            self.assertEqual(cpc.check_privacy_text("Ran in the sandbox", label="t"), [])
        raw_args = '{"Z": 1, "A": "/home/alice/file.go"}'
        obj = {"metadata": {"toolCall": {"argumentsJson": raw_args}}}
        out = cpc.Scrubber().scrub_value(obj)
        self.assertEqual(
            out["metadata"]["toolCall"]["argumentsJson"],
            '{"Z": 1, "A": "/home/fixture/file.go"}',
        )

    def test_scrub_directory_roundtrip_and_refusal(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "raw" / "case-one"
            dst = Path(td) / "out"
            src.mkdir(parents=True)
            cid = "11111111-2222-4333-8444-555555555555"
            payload = {"cascadeId": cid, "note": "/home/carol/project"}
            (src / "full.json").write_text(json.dumps(payload), encoding="utf-8")
            (src / "default.json").write_text(json.dumps(payload), encoding="utf-8")

            summary = cpc.scrub_directory(Path(td) / "raw", dst, id_start=0x10)
            self.assertEqual(summary["cases"][0]["id"], "10000000-0000-4000-8000-000000000010")
            s_full = json.loads((dst / "case-one" / "full.json").read_text(encoding="utf-8"))
            self.assertEqual(s_full["note"], "/home/fixture/project")

            # audit-sweep --save-full layout (corpus/<id>.trajectory.json + full/<id>.full.json + manifest.json)
            sweep = Path(td) / "sweep"
            (sweep / "corpus").mkdir(parents=True)
            (sweep / "full").mkdir(parents=True)
            (sweep / "corpus" / f"{cid}.trajectory.json").write_text(json.dumps(payload), encoding="utf-8")
            (sweep / "full" / f"{cid}.full.json").write_text(json.dumps(payload), encoding="utf-8")
            (sweep / "manifest.json").write_text(
                json.dumps(
                    {"manifestVersion": 5, "complete": True, "sessions": [{"fileId": cid, "readerSync": "verified"}]}
                ),
                encoding="utf-8",
            )
            sweep_out = Path(td) / "sweep-out"
            sweep_summary = cpc.scrub_directory(sweep, sweep_out, id_start=0x20)
            want_id = "10000000-0000-4000-8000-000000000020"
            self.assertEqual(sweep_summary["cases"][0]["slug"], want_id)
            self.assertEqual(sweep_summary["cases"][0]["id"], want_id)
            sw_full = json.loads((sweep_out / want_id / "full.json").read_text(encoding="utf-8"))
            self.assertEqual(sw_full["note"], "/home/fixture/project")

            # Reusing a raw dir with only_slugs must exclude stale pairs from earlier runs.
            stale = Path(td) / "raw" / "stale-case"
            stale.mkdir(parents=True)
            (stale / "full.json").write_text(json.dumps(payload), encoding="utf-8")
            (stale / "default.json").write_text(json.dumps(payload), encoding="utf-8")
            only_out = Path(td) / "only-out"
            only_summary = cpc.scrub_directory(Path(td) / "raw", only_out, only_slugs={"case-one"})
            self.assertEqual([c["slug"] for c in only_summary["cases"]], ["case-one"])
            self.assertFalse((only_out / "stale-case").exists())

            # Empty input directory must refuse rather than returning 0 cases.
            empty = Path(td) / "empty"
            empty.mkdir()
            with self.assertRaises(RuntimeError):
                cpc.scrub_directory(empty, Path(td) / "empty-out")

            # Colliding scrubbed folder names must keep both cases without overwriting.
            coll = Path(td) / "coll"
            for ip, cid_i in (("10.0.0.1", "11111111-2222-4333-8444-555555555555"), ("10.0.0.2", "22222222-3333-4444-8555-666666666666")):
                d = coll / f"case-{ip}"
                d.mkdir(parents=True)
                obj = json.dumps({"cascadeId": cid_i})
                (d / "full.json").write_text(obj, encoding="utf-8")
                (d / "default.json").write_text(obj, encoding="utf-8")
            coll_out = Path(td) / "coll-out"
            coll_sum = cpc.scrub_directory(coll, coll_out, id_start=0x30)
            slugs = [c["slug"] for c in coll_sum["cases"]]
            self.assertEqual(slugs, ["case-192.0.2.1", "case-192.0.2.1-2"])
            id1 = json.loads((coll_out / slugs[0] / "full.json").read_text(encoding="utf-8"))["cascadeId"]
            id2 = json.loads((coll_out / slugs[1] / "full.json").read_text(encoding="utf-8"))["cascadeId"]
            self.assertNotEqual(id1, id2)

    def test_live_capture_preserves_existing_keep_raw_mode_on_missing_token(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            shared = Path(td) / "shared"
            shared.mkdir(mode=0o750)
            os.chmod(shared, 0o750)
            with mock.patch.object(cpc, "setup_cleanroom_home", return_value=False):
                with self.assertRaises(RuntimeError):
                    cpc.run_live_capture(Path(td) / "out", keep_raw=shared, agy_bin="/bin/true")
            self.assertEqual(shared.stat().st_mode & 0o777, 0o750)

    def test_scrub_removes_entire_multiline_pem_block(self) -> None:
        pem = (
            "prefix\n"
            "-----BEGIN PRIVATE KEY-----\n"
            "MIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8wggE7\n"
            "-----END PRIVATE KEY-----\n"
            "suffix"
        )
        out = cpc.Scrubber().scrub_string(pem)
        self.assertNotIn("MIIBVQIBADAN", out)
        self.assertNotIn("END PRIVATE KEY", out)
        self.assertIn("prefix", out)
        self.assertIn("suffix", out)
        self.assertEqual(cpc.check_privacy_text(out, label="t"), [])

    def test_fetch_trajectory_refuses_empty_continuation_page(self) -> None:
        def fake_post(base_url, method, body, csrf_token=""):
            if method == "GetCascadeTrajectory":
                return {"trajectory": {"cascadeId": body["cascadeId"], "steps": [{"type": "STEP"}]}, "numTotalSteps": 2}
            return {"steps": []}

        with mock.patch.object(cpc, "_post_json", side_effect=fake_post):
            with self.assertRaises(RuntimeError):
                cpc._fetch_trajectory("http://127.0.0.1:1", "10000000-0000-4000-8000-000000000001", full=True)

    def test_fetch_trajectory_pages_singular_executor_metadata_total(self) -> None:
        calls = []

        def fake_post(base_url, method, body, csrf_token=""):
            calls.append((method, body))
            if method == "GetCascadeTrajectory":
                return {
                    "trajectory": {"cascadeId": body["cascadeId"], "executorMetadatas": [{"idx": 0}]},
                    "numTotalExecutorMetadata": 2,
                }
            self.assertEqual(method, "GetCascadeTrajectoryExecutorMetadatas")
            self.assertEqual(body["executorMetadataOffset"], 1)
            return {"executorMetadata": [{"idx": 1}]}

        with mock.patch.object(cpc, "_post_json", side_effect=fake_post):
            got = cpc._fetch_trajectory("http://127.0.0.1:1", "10000000-0000-4000-8000-000000000001", full=True)
        self.assertEqual(got["executorMetadatas"], [{"idx": 0}, {"idx": 1}])
        self.assertEqual(len(calls), 2)

    def test_fetch_trajectory_page_requests_match_go_reader(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        replies = {
            "GetCascadeTrajectory": {
                "trajectory": {"cascadeId": cid},
                "numTotalSteps": 1,
                "numTotalGeneratorMetadata": 1,
                "numTotalExecutorMetadata": 1,
            },
            "GetCascadeTrajectorySteps": {"steps": [{}]},
            "GetCascadeTrajectoryGeneratorMetadata": {"generatorMetadata": [{}]},
            "GetCascadeTrajectoryExecutorMetadatas": {"executorMetadata": [{}]},
        }
        verbose = {"trajectoryVerbosity": "CLIENT_TRAJECTORY_VERBOSITY_FULL", "disableRehydration": True}
        for full in (False, True):
            sent = {}

            def fake_post(base_url, method, body, csrf_token=""):
                sent[method] = body
                return json.loads(json.dumps(replies[method]))

            with self.subTest(full=full), mock.patch.object(cpc, "_post_json", side_effect=fake_post):
                cpc._fetch_trajectory("http://127.0.0.1:1", cid, full=full)
                del sent["GetCascadeTrajectory"]
                self.assertEqual(
                    sent,
                    {
                        "GetCascadeTrajectorySteps": {"cascadeId": cid, "stepOffset": 0, **(verbose if full else {})},
                        "GetCascadeTrajectoryGeneratorMetadata": {
                            "cascadeId": cid,
                            "generatorMetadataOffset": 0,
                            "includeMessages": True,
                        },
                        "GetCascadeTrajectoryExecutorMetadatas": {"cascadeId": cid, "executorMetadataOffset": 0},
                    },
                )

    def test_fetch_trajectory_holds_lists_to_the_advertised_total(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"

        def fetch(steps: list, **envelope: object) -> dict:
            reply = {"trajectory": {"cascadeId": cid, "steps": steps}, **envelope}
            with mock.patch.object(cpc, "_post_json", return_value=reply):
                return cpc._fetch_trajectory("http://127.0.0.1:1", cid, full=True)

        for total in (0, -1, "1", True, 100001):
            with self.subTest(total=total), self.assertRaises(RuntimeError):
                fetch([{}], numTotalSteps=total)
        with self.assertRaises(RuntimeError):
            fetch([{}, {}], numTotalSteps=1)
        self.assertEqual(fetch([{}])["steps"], [{}])
        self.assertEqual(fetch([{}], numTotalSteps=None)["steps"], [{}])
        self.assertEqual(fetch([], numTotalSteps=0)["steps"], [])

    def test_fetch_trajectory_reads_totals_in_any_case(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        for field, total_key, page_key in (
            ("steps", "NumTotalSteps", "steps"),
            ("generatorMetadata", "NUMTOTALGENERATORMETADATA", "generatorMetadata"),
            ("executorMetadatas", "numtotalexecutormetadata", "executorMetadata"),
        ):

            def fetch(**envelope: object) -> dict:
                first = {"trajectory": {"cascadeId": cid, field: [{}]}, **envelope}
                with mock.patch.object(cpc, "_post_json", side_effect=[first, {page_key: [{}]}]):
                    return cpc._fetch_trajectory("http://127.0.0.1:1", cid, full=True)

            with self.subTest(total_key):
                self.assertEqual(fetch(**{total_key: 2})[field], [{}, {}])
                self.assertEqual(fetch(**{total_key: None})[field], [{}])
                for total in (0, -1, "2", True, 100001, 2.0):
                    with self.subTest(total=total), self.assertRaisesRegex(RuntimeError, "(?i)total|items"):
                        fetch(**{total_key: total})
                other = total_key[0].swapcase() + total_key[1:]
                for first, second in ((2, 2), (None, 2), (2, None)):
                    with self.subTest(first=first, second=second):
                        with self.assertRaisesRegex(RuntimeError, "more than once"):
                            fetch(**{total_key: first, other: second})

    def test_fetch_trajectory_reads_page_keys_in_any_case(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        for field, total_key, page_key in (
            ("steps", "numTotalSteps", "Steps"),
            ("generatorMetadata", "numTotalGeneratorMetadata", "GENERATORMETADATA"),
            ("executorMetadatas", "numTotalExecutorMetadata", "executormetadata"),
        ):

            def fetch(page: dict) -> list:
                first = {"trajectory": {"cascadeId": cid, field: [{}]}, total_key: 2}
                with mock.patch.object(cpc, "_post_json", side_effect=[first, page]):
                    return cpc._fetch_trajectory("http://127.0.0.1:1", cid, full=True)[field]

            with self.subTest(page_key):
                self.assertEqual(fetch({page_key: [{}]}), [{}, {}])
                other = page_key[0].swapcase() + page_key[1:]
                with self.assertRaisesRegex(RuntimeError, "more than once"):
                    fetch({page_key: [{}], other: [{}]})

    def test_fetch_trajectory_refuses_an_object_where_a_list_belongs(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"

        def fetch(steps: object, *pages: dict) -> dict:
            first = {"trajectory": {"cascadeId": cid, "steps": steps}, "numTotalSteps": 2}
            with mock.patch.object(cpc, "_post_json", side_effect=[first, *pages]):
                return cpc._fetch_trajectory("http://127.0.0.1:1", cid, full=True)

        with self.assertRaisesRegex(RuntimeError, "not a list"):
            fetch([{}], {"Steps": {"next": {"status": "done"}}})
        with self.assertRaisesRegex(RuntimeError, "not a list"):
            fetch({"first": {}}, {"steps": [{}]})

    def test_fetch_trajectory_refuses_an_empty_value_where_a_list_belongs(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        for field, key, total_key in (
            ("steps", "steps", "numTotalSteps"),
            ("generatorMetadata", "GeneratorMetadata", "numTotalGeneratorMetadata"),
        ):
            for value in ({}, "", 0, False):
                for totals in ({}, {total_key: 0}, {total_key: 2}):
                    first = {"trajectory": {"cascadeId": cid, key: value}, **totals}
                    with self.subTest(key=key, value=value, totals=totals), mock.patch.object(
                        cpc, "_post_json", side_effect=[first, {field: [{}, {}]}]
                    ), self.assertRaisesRegex(RuntimeError, "not a list"):
                        cpc._fetch_trajectory("http://127.0.0.1:1", cid, full=True)

    def test_post_json_refuses_a_total_written_twice(self) -> None:
        def post(body: str) -> dict:
            with mock.patch.object(cpc.urllib.request, "urlopen") as urlopen:
                urlopen.return_value.__enter__.return_value.read.return_value = body.encode()
                return cpc._post_json("http://127.0.0.1:1", "GetCascadeTrajectory", {})

        for key in ("numTotalSteps", "NumTotalGeneratorMetadata", "numTotalExecutorMetadata"):
            with self.subTest(key), self.assertRaisesRegex(RuntimeError, "more than once"):
                post(f'{{"{key}": 2, "{key}": 1}}')
        self.assertEqual(post('{"numTotalSteps": 1, "other": 1, "other": 2}'), {"numTotalSteps": 1, "other": 2})

    def test_post_json_refuses_a_paged_list_written_twice(self) -> None:
        def post(body: str) -> dict:
            with mock.patch.object(cpc.urllib.request, "urlopen") as urlopen:
                urlopen.return_value.__enter__.return_value.read.return_value = body.encode()
                return cpc._post_json("http://127.0.0.1:1", "GetCascadeTrajectorySteps", {})

        for key in ("Steps", "generatorMetadata", "executorMetadata", "ExecutorMetadatas"):
            with self.subTest(key), self.assertRaisesRegex(RuntimeError, "more than once"):
                post(f'{{"{key}": [{{}}], "{key}": [{{}}]}}')

    def test_scrub_directory_refuses_partial_audit_sweep(self) -> None:
        cid1 = "11111111-2222-4333-8444-555555555555"
        cid2 = "22222222-3333-4444-8555-666666666666"

        def manifest(**extra: object) -> dict:
            sessions = [{"fileId": cid1, "readerSync": "verified"}]
            return {"manifestVersion": 5, "complete": True, "selected": 1, "sessions": sessions, **extra}

        cases = {
            # What a sweep leaves when the second session's full request fails.
            "failed-session": (manifest(complete=False, selected=2, failedId=cid2), [cid1, cid2], [cid1]),
            "not-complete": (manifest(complete=False), [cid1], [cid1]),
            "failed-id": (manifest(failedId=cid2), [cid1], [cid1]),
            "selected-disagrees": (manifest(selected=2), [cid1], [cid1]),
            "unlisted-file": (manifest(), [cid1, cid2], [cid1]),
            "no-manifest-unpaired": (None, [cid1, cid2], [cid1]),
        }
        for name, (man, corpus, full) in cases.items():
            with self.subTest(name), tempfile.TemporaryDirectory() as td:
                sweep = Path(td) / "sweep"
                for sub, ids, ext in (("corpus", corpus, "trajectory"), ("full", full, "full")):
                    (sweep / sub).mkdir(parents=True)
                    for cid in ids:
                        (sweep / sub / f"{cid}.{ext}.json").write_text(json.dumps({"cascadeId": cid}), encoding="utf-8")
                if man is not None:
                    (sweep / "manifest.json").write_text(json.dumps(man), encoding="utf-8")
                with self.assertRaises(RuntimeError):
                    cpc.scrub_directory(sweep, Path(td) / "out")

    def test_scrub_directory_refuses_unverified_conversations(self) -> None:
        cids = [f"{n}0000000-0000-4000-8000-000000000001" for n in "1234"]
        sessions = [
            {"fileId": cids[0], "readerSync": "verified"},
            {"fileId": cids[1], "readerSync": "unknown", "readerSyncReason": "invented reason"},
            {"fileId": cids[2], "readerSync": "incomplete", "readerSyncReason": "other reason"},
            {"fileId": cids[3]},
        ]
        with tempfile.TemporaryDirectory() as td:
            sweep, out = Path(td) / "sweep", Path(td) / "out"
            (sweep / "corpus").mkdir(parents=True)
            (sweep / "full").mkdir()
            for cid in cids:
                (sweep / "corpus" / f"{cid}.trajectory.json").write_text(json.dumps({"cascadeId": cid}), encoding="utf-8")
                # A downgraded conversation has no full response.
                if cid != cids[2]:
                    (sweep / "full" / f"{cid}.full.json").write_text(json.dumps({"cascadeId": cid}), encoding="utf-8")
            (sweep / "manifest.json").write_text(
                json.dumps({"manifestVersion": 5, "complete": True, "selected": 4, "sessions": sessions}),
                encoding="utf-8",
            )
            for only in (None, {cids[0]}):
                with self.subTest(only=only), self.assertRaises(RuntimeError) as caught:
                    cpc.scrub_directory(sweep, out, only_slugs=only)
                message = str(caught.exception)
                for named in (
                    f"{cids[1]} (unknown: invented reason)",
                    f"{cids[2]} (incomplete: other reason)",
                    f"{cids[3]} (no state: no reason)",
                ):
                    self.assertIn(named, message)
                self.assertNotIn(cids[0], message)
                self.assertEqual(list(out.iterdir()), [])

            # The pair alone, outside the sweep, can still be imported on purpose.
            pair = Path(td) / "refusal-case"
            pair.mkdir()
            shutil.copy(sweep / "corpus" / f"{cids[1]}.trajectory.json", pair / "default.json")
            shutil.copy(sweep / "full" / f"{cids[1]}.full.json", pair / "full.json")
            self.assertEqual([c["slug"] for c in cpc.scrub_directory(pair, out)["cases"]], ["refusal-case"])

    def test_scrub_directory_refuses_a_sweep_without_a_manifest(self) -> None:
        cid = "11111111-2222-4333-8444-555555555555"
        with tempfile.TemporaryDirectory() as td:
            sweep, out = Path(td) / "sweep", Path(td) / "out"
            for sub, ext in (("corpus", "trajectory"), ("full", "full")):
                (sweep / sub).mkdir(parents=True)
                (sweep / sub / f"{cid}.{ext}.json").write_text(json.dumps({"cascadeId": cid}), encoding="utf-8")
            with self.assertRaisesRegex(RuntimeError, "without manifest.json .*records no readerSync"):
                cpc.scrub_directory(sweep, out)
            self.assertEqual(list(out.iterdir()), [])

    def test_main_live_forwards_id_start_and_exits_nonzero_on_zero_captured(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            out = Path(td) / "out"
            with mock.patch.object(cpc, "run_live_capture", return_value={"captured": 1}) as m:
                rc = cpc.main(["--live", "--id-start", "4096", "--out", str(out)])
            self.assertEqual(rc, 0)
            self.assertEqual(m.call_args.kwargs["id_start"], 4096)

            with mock.patch.object(cpc, "run_live_capture", return_value={"captured": 0, "error": "none"}):
                rc = cpc.main(["--live", "--out", str(out)])
            self.assertEqual(rc, 1)

    def test_main_scrub_writes_only_the_named_conversation(self) -> None:
        cids = [f"{n}0000000-0000-4000-8000-000000000001" for n in "12"]
        with tempfile.TemporaryDirectory() as td:
            sweep, out = Path(td) / "sweep", Path(td) / "out"
            for sub, ext in (("corpus", "trajectory"), ("full", "full")):
                (sweep / sub).mkdir(parents=True)
                for cid in cids:
                    (sweep / sub / f"{cid}.{ext}.json").write_text(json.dumps({"cascadeId": cid}), encoding="utf-8")
            sessions = [{"fileId": cid, "readerSync": "verified"} for cid in cids]
            (sweep / "manifest.json").write_text(
                json.dumps({"complete": True, "selected": 2, "sessions": sessions}), encoding="utf-8"
            )
            self.assertEqual(cpc.main(["--scrub", str(sweep), "--out", str(out), "--only", cids[0]]), 0)
            self.assertEqual(len(list(out.iterdir())), 1)

    def test_main_refuses_an_only_name_that_matches_nothing(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            pair, out = Path(td) / "one", Path(td) / "out"
            pair.mkdir()
            for name in ("full.json", "default.json"):
                (pair / name).write_text("{}", encoding="utf-8")
            with mock.patch("sys.stderr") as stderr:
                self.assertEqual(cpc.main(["--scrub", str(pair), "--out", str(out), "--only", "one", "--only", "tow"]), 1)
            self.assertIn("tow", "".join(str(c.args[0]) for c in stderr.write.call_args_list))
            self.assertEqual(list(out.iterdir()), [])
            slug = cpc.DEFAULT_EXERCISES[0].slug
            with mock.patch.object(cpc, "run_live_capture") as live, self.assertRaises(SystemExit):
                cpc.main(["--live", "--out", str(out), "--only", slug, "--only", "tow"])
            live.assert_not_called()

    def test_write_private_text_sets_0600_mode(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "sub" / "full.json"
            cpc._write_private_text(p, "{}\n")
            self.assertEqual(p.stat().st_mode & 0o077, 0)
            self.assertEqual(p.parent.stat().st_mode & 0o077, 0)


class TestPrivacyGate(unittest.TestCase):
    def test_refuses_home_paths(self) -> None:
        for sample in ("/home/alice/dev", "/Users/bob/work"):
            issues = cpc.check_privacy_text(sample, label="t")
            self.assertTrue(issues, f"expected refusal for {sample}")
        self.assertEqual(cpc.check_privacy_text("/home/fixture/dev", label="t"), [])

    def test_refuses_private_and_tailnet_ips_and_hosts(self) -> None:
        for sample in (
            "10.1.2.3",
            "192.168.10.20",
            "172.20.5.6",
            "100.64.12.34",
            "100.100.100.100",
            "node.tail9999.ts.net",
            "printer.local",
            "nas.lan",
        ):
            issues = cpc.check_privacy_text(sample, label="t")
            self.assertTrue(issues, f"expected refusal for {sample}")
        for ok in ("127.0.0.1", "192.0.2.1", "198.51.100.7", "203.0.113.9", "fixture.example.test"):
            self.assertEqual(cpc.check_privacy_text(ok, label="t"), [])

    def test_refuses_non_example_emails(self) -> None:
        self.assertTrue(cpc.check_privacy_text("user@acme.org", label="t"))
        for ok in ("a@example.com", "b@example.org", "c@example.test"):
            self.assertEqual(cpc.check_privacy_text(ok, label="t"), [])

    def test_refuses_real_secret_patterns(self) -> None:
        samples = [
            "sk-" + ("A" * 24),
            "ghp_" + ("b" * 24),
            "AKIA" + ("1" * 16),
            "AIza" + ("c" * 32),
            "ya29." + ("d" * 24),
            "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signaturepart",
            "-----BEGIN RSA PRIVATE KEY-----",
            "-----END PRIVATE KEY-----",
        ]
        for s in samples:
            self.assertTrue(cpc.check_privacy_text(s, label="t"), f"expected refusal for {s[:12]}")
            self.assertTrue(
                cpc.check_privacy_text(s, allow_synthetic_secrets=True, label="t"),
                f"expected refusal even with syntheticSecrets for {s[:12]}",
            )
        self.assertEqual(
            cpc.check_privacy_text(
                "FAKE_TEST_API_KEY_1234567890abcdef", allow_synthetic_secrets=True, label="t"
            ),
            [],
        )

    def test_synthetic_marker_inside_credential_value(self) -> None:
        scrubber = cpc.Scrubber(allow_synthetic_secrets=True)
        strict = cpc.Scrubber()
        for s in (
            "sk-ant-" + "FAKE_TEST_0123456789abcdef",
            "-----BEGIN PRIVATE KEY-----\nFAKE_TEST_KEY\n-----END PRIVATE KEY-----",
        ):
            self.assertEqual(scrubber.scrub_string(s), s)
            self.assertEqual(scrubber.scrub_value({"apiKey": s}), {"apiKey": s})
            self.assertEqual(cpc.check_privacy_text(s, allow_synthetic_secrets=True, label="t"), [])
            self.assertEqual(strict.scrub_string(s), "fixture-redacted")
            self.assertTrue(cpc.check_privacy_text(s, label="t"))

    def test_scrubs_and_refuses_tailnet_hosts(self) -> None:
        host = "https://box.corp.tailnet/x"
        self.assertTrue(cpc.check_privacy_text(host, label="t"))
        self.assertNotIn("tailnet", cpc.Scrubber().scrub_string(host))

    def test_committed_corpus_passes_privacy_gate(self) -> None:
        corpus = Path(__file__).resolve().parent.parent / "testdata" / "validation"
        self.assertEqual(cpc.check_privacy_corpus(corpus), [])

    def test_planted_secrets_require_the_synthetic_flag(self) -> None:
        source = Path(__file__).resolve().parent.parent / "testdata" / "validation"
        with tempfile.TemporaryDirectory() as td:
            corpus = Path(td) / "validation"
            shutil.copytree(source, corpus)
            manifest_path = corpus / "manifest.json"
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            flagged = [c for c in manifest["cases"] if c.get("syntheticSecrets")]
            self.assertIn("syn-synthetic-secrets", [c["slug"] for c in flagged])
            for case in flagged:
                del case["syntheticSecrets"]
            manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
            issues = cpc.check_privacy_corpus(corpus)
        for name in ("full.json", "default.json"):
            rel = f"cases/syn-synthetic-secrets/{name}: holds FAKE_TEST_"
            self.assertTrue(any(i.startswith(rel) for i in issues), issues)

    def test_finds_a_marker_split_between_reply_pieces(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        pieces = [{"text": {"text": "API_KEY=FAKE_"}}, {"text": {"text": "TEST_API_KEY_1234567890abcdef"}}]
        step = {"plannerResponse": {"steps": [{"content": {"content": pieces}}]}}
        pair = json.dumps({"cascadeId": cid, "steps": [step]})
        case = {"id": cid, "slug": "split", "fullFile": "full.json", "defaultFile": "default.json"}
        listed = [f"{n}: holds FAKE_TEST_ values" for n in ("full.json", "default.json")]
        for name, cases, want in (
            ("unflagged", [case], listed),
            ("flagged", [{**case, "syntheticSecrets": True}], []),
            ("unlisted", [], sorted(listed)),
        ):
            with self.subTest(name), tempfile.TemporaryDirectory() as td:
                corpus = Path(td)
                for file_name in ("full.json", "default.json"):
                    (corpus / file_name).write_text(pair, encoding="utf-8")
                (corpus / "manifest.json").write_text(json.dumps({"cases": cases}), encoding="utf-8")
                got = [i.split(" but no case")[0] for i in cpc.check_privacy_corpus(corpus)]
                self.assertEqual(got, want)

    def test_reads_reply_keys_in_any_case(self) -> None:
        def reply(trajectory: str, steps: str, planner: str, content: str, text: str) -> dict:
            pieces = [{text: {text: "ghp_" + "ABC"}}, {text: {text: "DEFGHIJKLMNOP"}}]
            step = {planner: {steps: [{content: {content: pieces}}]}}
            return {trajectory: {steps: [step]}}

        for keys in (
            ("Trajectory", "steps", "plannerResponse", "content", "text"),
            ("trajectory", "Steps", "plannerResponse", "content", "text"),
            ("TRAJECTORY", "STEPS", "PlannerResponse", "content", "text"),
            ("trajectory", "steps", "plannerResponse", "Content", "Text"),
        ):
            with self.subTest(keys=keys):
                issues = cpc.check_privacy_json(reply(*keys))
                self.assertTrue(any("<joined>: secret pattern" in i for i in issues), issues)
        both = {"Steps": reply("t", "steps", "plannerResponse", "content", "text")["t"]["steps"], "steps": []}
        self.assertTrue(cpc.check_privacy_json(both))

    def test_reads_two_spellings_of_a_reply_key_in_wire_order(self) -> None:
        head, tail = "API_KEY=FAKE_", "TEST_API_KEY_1234567890abcdef"
        rest = {"text": {"text": tail}}
        layouts = {
            "string": [{"text": {"text": "ok", "Text": head}}, rest],
            "object": [{"text": {"text": "ok"}, "Text": {"text": head}}, rest],
            "kept": [{"text": {"text": head}, "Text": {}}, rest],
            "null": [{"text": {"text": head, "Text": None}}, rest],
        }
        for name, pieces in layouts.items():
            with self.subTest(name):
                step = {"plannerResponse": {"steps": [{"content": {"content": pieces}}]}}
                replies = [reply for _, reply in cpc._iter_split_replies({"steps": [step]})]
                self.assertEqual(replies, [head + tail])

    def test_joins_replies_as_the_reader_does(self) -> None:
        # The Go test TestSplitReplyReadsKeysAsTheReader reads the same table.
        table = Path(__file__).resolve().parent.parent / "internal/validation/testdata/reply_spellings.json"
        for case in json.loads(table.read_text(encoding="utf-8")):
            with self.subTest(case["name"]):
                replies = [reply for _, reply in cpc._iter_split_replies({"steps": [case["step"]]})]
                self.assertEqual(replies, [case["want"]])

    def test_finds_an_escaped_marker_and_reads_several_documents(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        pieces = [{"text": {"text": "API_KEY=FAKE_"}}, {"text": {"text": "TEST_API_KEY_1234567890abcdef"}}]
        step = {"plannerResponse": {"steps": [{"content": {"content": pieces}}]}}
        plain = json.dumps({"cascadeId": cid})
        bodies = {
            "escaped": json.dumps({"cascadeId": cid, "note": "FAKE_TEST_1"}).replace("TEST_", "TEST\\u005f"),
            "documents": plain + "\n" + json.dumps({"cascadeId": cid, "steps": [step]}),
        }
        case = {"id": cid, "slug": "c", "fullFile": "case.json"}
        for body_name, body in bodies.items():
            for name, cases in (("unflagged", [case]), ("unlisted", [])):
                with self.subTest(body=body_name, name=name), tempfile.TemporaryDirectory() as td:
                    corpus = Path(td)
                    (corpus / "case.json").write_text(body, encoding="utf-8")
                    (corpus / "manifest.json").write_text(json.dumps({"cases": cases}), encoding="utf-8")
                    got = [i.split(" but no case")[0] for i in cpc.check_privacy_corpus(corpus)]
                    self.assertEqual(got, ["case.json: holds FAKE_TEST_ values"])
        # A listed file that holds no JSON, or a second document for another conversation, is refused.
        other = json.dumps({"cascadeId": "10000000-0000-4000-8000-000000000002"})
        for body, want in (("", "could not be checked"), (plain + "x", "could not be checked"),
                           (plain + other, "!= manifest id")):
            with self.subTest(body=body), tempfile.TemporaryDirectory() as td:
                corpus = Path(td)
                (corpus / "case.json").write_text(body, encoding="utf-8")
                listed = {**case, "defaultFile": "case.json", "expectedVerdict": "verified"}
                del listed["fullFile"]
                (corpus / "manifest.json").write_text(json.dumps({"cases": [listed]}), encoding="utf-8")
                self.assertIn(want, "\n".join(cpc.check_privacy_corpus(corpus)))

    def test_finds_values_on_a_later_line_of_serialized_json(self) -> None:
        token = "ghp_" + "ABCDEFGHIJKLMNOP"
        arguments = json.dumps({"Content": "first line\n" + token})
        self.assertIn("\\n" + token, arguments)
        step = {"metadata": {"toolCall": {"argumentsJson": arguments}}}
        self.assertTrue(cpc.check_privacy_json({"steps": [step]}, label="t"))
        saved = cpc.Scrubber().scrub_value(step)["metadata"]["toolCall"]["argumentsJson"]
        self.assertEqual(json.loads(saved), {"Content": "first line\nfixture-redacted"})
        values = (
            token,
            "npm_" + "b" * 24,
            "AKIA" + "1" * 16,
            "192.168.1.42",
            "/home/realperson/file",
            "12345678-1234-4123-8123-123456789abc",
        )
        for value in values:
            for escape in ("\\n", "\\t", "\\r\\n", "\\u000a", "\\u003e", "\\\\n"):
                with self.subTest(value=value, escape=escape):
                    text = "first" + escape + value
                    self.assertTrue(cpc.check_privacy_text(text, label="t"))
                    self.assertNotIn(value, cpc.Scrubber().scrub_string(text))
        # A backslash that belongs to a path does not hide what follows it.
        self.assertTrue(cpc.check_privacy_text("C:\\keys\\tskey-" + "c" * 16, label="t"))

    def test_refuses_a_credential_split_between_reply_pieces(self) -> None:
        head, tail = "ghp_" + "ABC", "DEFGHIJKLMNOP"

        def piece(text: str) -> dict:
            return {"text": {"text": text}}

        layouts = {
            "content": {"content": {"content": [piece(head), piece(tail)]}},
            "across": {"content": {"content": [piece(head)]}, "modelOutput": {"content": [piece(tail)]}},
            "bare": {"modelOutput": {"content": [piece(head)]}, "text": {"text": tail}},
        }
        cid = "10000000-0000-4000-8000-000000000001"
        for name, reply in layouts.items():
            with self.subTest(layout=name), tempfile.TemporaryDirectory() as td:
                pair = {"cascadeId": cid, "steps": [{"plannerResponse": {"steps": [reply]}}]}
                raw = Path(td) / "raw" / "split"
                raw.mkdir(parents=True)
                for file_name in ("full.json", "default.json"):
                    (raw / file_name).write_text(json.dumps(pair), encoding="utf-8")
                with self.assertRaisesRegex(RuntimeError, "github-classic-token"):
                    cpc.scrub_directory(raw.parent, Path(td) / "out")
                corpus = raw.parent
                case = {"id": cid, "slug": "split", "fullFile": "split/full.json",
                        "defaultFile": "split/default.json"}
                (corpus / "manifest.json").write_text(json.dumps({"cases": [case]}), encoding="utf-8")
                issues = cpc.check_privacy_corpus(corpus)
                self.assertTrue(any("<joined>: secret pattern" in i for i in issues), issues)
                (corpus / "manifest.json").write_text(json.dumps({"cases": []}), encoding="utf-8")
                issues = cpc.check_privacy_corpus(corpus)
                self.assertTrue(any("<joined>: secret pattern" in i for i in issues), issues)

    def test_a_match_after_an_escape_hides_no_other_match(self) -> None:
        # Each value begins at a word boundary inside something that is allowed
        # and begins earlier, right after the escape.
        for text, private in (
            ("a\\n5.10.0.0.1", "10.0.0.1"),
            ("a\\n1.192.168.1.5", "192.168.1.5"),
            ("a\\u000a5.10.0.0.1", "10.0.0.1"),
        ):
            with self.subTest(text=text):
                issues = cpc.check_privacy_text(text, label="t")
                self.assertIn(f"t: private/tailnet IP {private!r}", issues)
                self.assertNotIn(private, cpc.Scrubber().scrub_string(text))

    def test_an_argument_named_like_a_reply_is_only_an_argument(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        pieces = [{"text": {"text": "ghp_" + "ABC"}}, {"text": {"text": "DEFGHIJKLMNOP"}}]
        shapes: list = [None, 1, "x", [1], [], {}]
        for inner in (None, 1, True, "x", {}, [1], [None]):
            shapes.append({"steps": inner})
            shapes.append({"steps": [{"content": inner, "modelOutput": inner, "text": inner}]})
            shapes.append({"steps": [{"content": {"content": inner}, "text": {"text": inner}}]})
        shapes.append({"steps": [{"content": {"content": pieces}}]})
        arguments = [{"plannerResponse": shape} for shape in shapes]
        arguments.append({"steps": [{"plannerResponse": shapes[-1]}]})
        for argument in arguments:
            with self.subTest(argument=argument), tempfile.TemporaryDirectory() as td:
                step = {"type": "CORTEX_STEP_TYPE_RPC_ACTION", "rpcAction": {"arguments": argument}}
                raw = Path(td) / "raw" / "odd"
                raw.mkdir(parents=True)
                for name in ("full.json", "default.json"):
                    (raw / name).write_text(json.dumps({"cascadeId": cid, "steps": [step]}), encoding="utf-8")
                cpc.scrub_directory(raw.parent, Path(td) / "out")
                self.assertEqual(cpc.check_privacy_json({"steps": [step]}), [])
        # The same shapes where a reply stands do not stop the check either.
        for shape in shapes[:-1]:
            with self.subTest(reply=shape):
                self.assertEqual(cpc.check_privacy_json({"steps": [{"plannerResponse": shape}]}), [])
        wrapped = {"trajectory": {"steps": [{"plannerResponse": shapes[-1]}]}}
        self.assertTrue(cpc.check_privacy_json(wrapped))

    def test_a_check_that_crashes_refuses(self) -> None:
        with mock.patch.object(cpc, "_iter_split_replies", side_effect=TypeError("boom")):
            self.assertEqual(cpc.check_privacy_json({}, label="t"), ["t: could not be checked (TypeError)"])
            with tempfile.TemporaryDirectory() as td:
                corpus = Path(td)
                (corpus / "manifest.json").write_text('{"cases": []}', encoding="utf-8")
                (corpus / "extra.json").write_text("{}", encoding="utf-8")
                self.assertIn("extra.json: could not be checked (TypeError)", cpc.check_privacy_corpus(corpus))

    def test_a_very_deeply_nested_file_is_refused_in_plain_words(self) -> None:
        cid = "10000000-0000-4000-8000-000000000001"
        with tempfile.TemporaryDirectory() as td:
            corpus, out = Path(td) / "corpus", Path(td) / "out"
            corpus.mkdir()
            case = {"id": cid, "slug": "deep", "fullFile": "full.json"}
            (corpus / "manifest.json").write_text(json.dumps({"cases": [case]}), encoding="utf-8")
            for name in ("full.json", "default.json"):
                for depth in (5000, 200000):
                    (corpus / name).write_text("[" * depth + "]" * depth, encoding="utf-8")
                    with self.subTest(name=name, depth=depth):
                        issues = cpc.check_privacy_corpus(corpus)
                        self.assertTrue(any("could not be checked (RecursionError)" in i for i in issues), issues)
            (corpus / "full.json").write_text("[" * 5000 + "]" * 5000, encoding="utf-8")
            with mock.patch("sys.stderr"):
                self.assertEqual(cpc.main(["--scrub", str(corpus), "--out", str(out)]), 1)

    def test_scrub_from_inside_a_single_conversation_directory(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            conv = Path(td) / "one"
            conv.mkdir()
            for name in ("full.json", "default.json"):
                (conv / name).write_text(
                    json.dumps({"cascadeId": "20000000-1111-4000-8000-000000000009", "steps": []}),
                    encoding="utf-8",
                )
            cwd = os.getcwd()
            os.chdir(conv)
            try:
                summary = cpc.scrub_directory(Path("."), Path("../fresh"))
            finally:
                os.chdir(cwd)
            self.assertEqual([c["slug"] for c in summary["cases"]], ["one"])
            self.assertTrue((Path(td) / "fresh" / "one" / "full.json").is_file())

    def test_refuses_non_canonical_uuid_and_mismatch(self) -> None:
        self.assertTrue(
            cpc.check_privacy_text("12345678-1234-4123-8123-123456789abc", label="t")
        )
        self.assertEqual(
            cpc.check_privacy_text("10000000-0000-4000-8000-0000000000ff", label="t"), []
        )
        with tempfile.TemporaryDirectory() as td:
            cdir = Path(td)
            (cdir / "cases" / "m").mkdir(parents=True)
            (cdir / "cases" / "m" / "full.json").write_text(
                json.dumps({"cascadeId": "10000000-0000-4000-8000-000000000002"}),
                encoding="utf-8",
            )
            (cdir / "cases" / "m" / "default.json").write_text(
                json.dumps({"cascadeId": "10000000-0000-4000-8000-000000000002"}),
                encoding="utf-8",
            )
            (cdir / "manifest.json").write_text(
                json.dumps(
                    {
                        "version": 1,
                        "agyVersion": "1.6.4",
                        "cases": [
                            {
                                "id": "10000000-0000-4000-8000-000000000001",
                                "slug": "m",
                                "surface": "cli",
                                "storage": "sqlite",
                                "origin": "synthetic",
                                "expectedVerdict": "verified",
                                "fullFile": "cases/m/full.json",
                                "defaultFile": "cases/m/default.json",
                            }
                        ],
                    }
                ),
                encoding="utf-8",
            )
            issues = cpc.check_privacy_corpus(cdir)
            self.assertTrue(any("cascadeId" in i for i in issues))

    def test_check_privacy_corpus_scans_binary_file(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            cdir = Path(td)
            (cdir / "binaries").mkdir()
            (cdir / "binaries" / "bad.db").write_bytes(b"\x00\xffconnect to 192.168.1.20 or bob@company.io\x00")
            (cdir / "manifest.json").write_text(
                json.dumps(
                    {
                        "version": 1,
                        "agyVersion": "1.6.4",
                        "cases": [
                            {
                                "id": "10000000-0000-4000-8000-000000000001",
                                "slug": "bin",
                                "surface": "cli",
                                "storage": "binary",
                                "origin": "synthetic",
                                "expectedVerdict": "verified",
                                "binaryFile": "binaries/bad.db",
                            }
                        ],
                    }
                ),
                encoding="utf-8",
            )
            issues = cpc.check_privacy_corpus(cdir)
            self.assertTrue(any("192.168.1.20" in i for i in issues), issues)
            self.assertTrue(any("bob@company.io" in i for i in issues), issues)

            # Unregistered files sitting in the corpus dir must also be scanned.
            (cdir / "raw-copy.json").write_text('{"t":"ya29.' + ("a" * 24) + '"}', encoding="utf-8")
            issues = cpc.check_privacy_corpus(cdir)
            self.assertTrue(any("raw-copy.json" in i for i in issues), issues)


class TestCleanroomHelpers(unittest.TestCase):
    def test_synthetic_workspace_assets(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            ws = Path(td) / "ws"
            cpc.create_synthetic_workspace(ws)
            self.assertTrue((ws / "sample.png").read_bytes().startswith(b"\x89PNG\r\n\x1a\n"))
            pdf = (ws / "sample.pdf").read_bytes()
            self.assertTrue(pdf.startswith(b"%PDF-1.4\n"))
            self.assertIn(b"%%EOF", pdf)
            with zipfile.ZipFile(ws / "sample.xlsx", "r") as zf:
                self.assertIn("xl/worksheets/sheet1.xml", zf.namelist())
            self.assertIn("FIXTURE_NEEDLE", (ws / "hello.go").read_text(encoding="utf-8"))
            self.assertIn("name: fixture-skill", (ws / ".agents/skills/fixture-skill/SKILL.md").read_text(encoding="utf-8"))

    def test_clean_env_strips_secrets_and_isolates_home(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            home = Path(td) / "home"
            with mock.patch.dict(
                os.environ,
                {
                    "OPENAI_API_KEY": "should-be-stripped",
                    "GH_TOKEN": "should-be-stripped",
                    "ANTHROPIC_API_KEY": "should-be-stripped",
                    "LANG": "C.UTF-8",
                },
                clear=True,
            ):
                env = cpc.build_clean_env(home, "/usr/bin/env")
            self.assertEqual(env["HOME"], str(home))
            self.assertEqual(env["USER"], "fixture")
            self.assertNotIn("OPENAI_API_KEY", env)
            self.assertNotIn("GH_TOKEN", env)
            self.assertNotIn("ANTHROPIC_API_KEY", env)
            self.assertFalse(cpc.setup_cleanroom_home(home, symlink_oauth=False))
            self.assertFalse((home / ".gemini" / "antigravity-cli" / "conversations").exists())

    def test_setup_cleanroom_home_links_only_the_sign_in_files_that_exist(self) -> None:
        unified = {"antigravity-oauth-token-unified", "antigravity-oauth-token-unified-session"}
        for present in ({"antigravity-oauth-token"}, unified, set()):
            with self.subTest(present=sorted(present)), tempfile.TemporaryDirectory() as td:
                real, temp = Path(td) / "real", Path(td) / "temp"
                store = real / ".gemini" / "antigravity-cli"
                store.mkdir(parents=True)
                for name in present | {"settings.json"}:
                    (store / name).write_text("x", encoding="utf-8")
                with mock.patch.object(cpc.Path, "home", return_value=real):
                    self.assertEqual(cpc.setup_cleanroom_home(temp, symlink_oauth=True), bool(present))
                linked = {p.name for p in (temp / ".gemini" / "antigravity-cli").iterdir()}
                self.assertEqual(linked, present)

    def test_live_capture_marks_an_ssh_session_only_for_the_unified_sign_in(self) -> None:
        for name, marked in (("antigravity-oauth-token", False), ("antigravity-oauth-token-unified", True)):
            with self.subTest(name=name), tempfile.TemporaryDirectory() as td:
                store = Path(td) / "real" / ".gemini" / "antigravity-cli"
                store.mkdir(parents=True)
                (store / name).write_text("x", encoding="utf-8")
                done = mock.Mock(returncode=1, stderr="")
                with mock.patch.object(cpc.Path, "home", return_value=Path(td) / "real"), mock.patch.object(
                    cpc.subprocess, "run", return_value=done
                ) as run:
                    cpc.run_live_capture(
                        Path(td) / "out", exercises=cpc.DEFAULT_EXERCISES[:1], agy_bin="/bin/true"
                    )
                self.assertEqual("SSH_CONNECTION" in run.call_args.kwargs["env"], marked)

    def test_scrub_replaces_session_number(self) -> None:
        self.assertEqual(cpc.Scrubber().scrub_value({"sessionID": "-635560606"}), {"sessionID": "0"})


if __name__ == "__main__":
    unittest.main()
