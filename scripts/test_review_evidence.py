import hashlib
import json
import pathlib
import tempfile
import unittest
from unittest import mock

import review_evidence as tool

ID = "018e7d5c-e65b-41bc-97dd-0ef7890769c5"


class ReviewEvidence(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.dir = pathlib.Path(folder.name)
        home = mock.patch.object(tool.pathlib.Path, "home", return_value=pathlib.PurePosixPath("/home/someone"))
        home.start()
        self.addCleanup(home.stop)

    def test_calls_lists_prompts_and_arguments_without_private_names(self):
        steps = [
            {"type": "CORTEX_STEP_TYPE_USER_INPUT", "status": "CORTEX_STEP_STATUS_DONE",
             "userInput": {"userResponse": "Read /home/someone/ws/a.png\nthen stop"}},
            {"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_ERROR",
             "metadata": {"toolCall": {"name": "manage_subagents", "argumentsJson":
                                       json.dumps({"ids": [ID, ID.upper()], "uri": "file:%2Fhome%2Fsomeone%2Fx"})}}},
            {"type": "CORTEX_STEP_TYPE_RUN_COMMAND", "status": "CORTEX_STEP_STATUS_DONE",
             "runCommand": {"commandLine": "go test ./x", "cwd": "/home/someone/ws",
                            "combinedOutput": {"full": "secret"}, "outputString": "secret"}},
            {"type": "CORTEX_STEP_TYPE_PLANNER_RESPONSE", "status": "CORTEX_STEP_STATUS_DONE",
             "metadata": None, "plannerResponse": {"response": "done", "toolCalls": [
                 {"id": "c1", "name": "invoke_subagent", "argumentsJson": "{\"Prompt\":\"make a file\"}"}]}},
        ]
        source = self.dir / "one.json"
        source.write_text(json.dumps({"trajectory": {"steps": steps}}))
        self.assertEqual(tool.calls([source]).splitlines(), [
            "conversation 1: 4 steps",
            "  0 | USER_INPUT | DONE | \"Read ~/ws/a.png\\nthen stop\"",
            "  1 | GENERIC | ERROR | manage_subagents | {\"ids\": [\"id-1\", \"id-1\"], \"uri\": \"file:~%2Fx\"}",
            "  2 | RUN_COMMAND | DONE | no saved call | "
            "{\"runCommand\": {\"commandLine\": \"go test ./x\", \"cwd\": \"~/ws\"}}",
            "  3 | PLANNER_RESPONSE | DONE | asked for | invoke_subagent | {\"Prompt\":\"make a file\"}",
        ])

    def test_calls_names_the_real_mcp_tool_and_allows_a_missing_status(self):
        source = self.dir / "one.json"
        source.write_text(json.dumps({"steps": [{"type": "CORTEX_STEP_TYPE_MCP_TOOL",
            "metadata": {"toolCall": {"id": "c", "name": "call_mcp_tool"}},
            "mcpTool": {"serverName": "echo", "toolCall": {"name": "ping", "argumentsJson": "{\"a\":1}"},
                        "resultString": "secret"}}]}))
        self.assertEqual(tool.calls([source]).splitlines()[1],
                         "  0 | MCP_TOOL | no saved status | call_mcp_tool |  | echo | ping | {\"a\":1}")

    def test_an_encoded_home_folder_is_found(self):
        with mock.patch.object(tool.pathlib.Path, "home", return_value=pathlib.PurePosixPath("/home/Jos\u00e9 B")):
            self.assertEqual(tool.clean("file:///home/Jos%C3%A9%20B/x /home/Jos\u00e9 B/y", {}), "file://~/x ~/y")

    def test_manifest_refuses_names_that_differ_only_in_case(self):
        for name in ("Audit.txt", "audit.txt"):
            (self.dir / name).write_text("x")
        if len(list(self.dir.iterdir())) == 2:  # a case-insensitive disk keeps one
            with self.assertRaisesRegex(ValueError, "capital"):
                tool.manifest(self.dir)

    def test_calls_refuses_part_of_a_conversation(self):
        source = self.dir / "one.json"
        source.write_text(json.dumps({"numTotalSteps": 2, "trajectory": {"steps": [
            {"type": "CORTEX_STEP_TYPE_FINISH", "status": "CORTEX_STEP_STATUS_DONE"}]}}))
        with self.assertRaisesRegex(ValueError, "1 of 2 steps"):
            tool.calls([source])

    def test_manifest_keeps_another_manifest(self):
        (self.dir / "a.txt").write_text("x")
        (self.dir / "manifest.json").write_text('{"complete": true}')
        with self.assertRaisesRegex(ValueError, "rename"):
            tool.manifest(self.dir)
        self.assertEqual((self.dir / "manifest.json").read_text(), '{"complete": true}')

    def test_clean_output_passes_the_manifest_check(self):
        text = tool.clean(f"/home/someone/store/{ID}.db verified\n{ID} again\n", {})
        self.assertEqual(text, "~/store/id-1.db verified\nid-1 again\n")
        (self.dir / "audit.txt").write_text(text)
        self.assertEqual(tool.manifest(self.dir), 1)

    def test_manifest_refuses_more_than_wu_accepts(self):
        for number in range(16):
            (self.dir / f"{number}.txt").write_text("x")
        self.assertEqual(tool.manifest(self.dir), 16)
        with mock.patch.object(tool, "MAX_BYTES", 100), self.assertRaisesRegex(ValueError, "bytes"):
            tool.manifest(self.dir)
        (self.dir / "16.txt").write_text("x")
        with self.assertRaisesRegex(ValueError, "17 files"):
            tool.manifest(self.dir)

    def test_manifest_lists_each_file_and_leaves_itself_out(self):
        (self.dir / "sweep.txt").write_text("1457 fetched\n")
        for _ in range(2):
            self.assertEqual(tool.main(["manifest", str(self.dir)]), 0)
        self.assertEqual(json.loads((self.dir / "manifest.json").read_text()), {
            "format": "wu-review-evidence/1",
            "files": [{"name": "sweep.txt", "bytes": 13, "sha256": hashlib.sha256(b"1457 fetched\n").hexdigest()}]})

    def test_manifest_refuses_private_or_unusable_files(self):
        for name, text, reason in (("a.txt", "/home/someone/x", "home folder"),
                                   ("a.txt", "%2fhome%2fsomeone", "home folder"),
                                   ("a.txt", "\x1b[32mok", "control"), ("a" * 97 + ".txt", "x", "plain"), ("a.txt", ID, "conversation ID"),
                                   (f"{ID}.txt", "12 steps", "conversation ID"),
                                   ("a.db", "x", "plain"), (None, None, "no evidence")):
            with self.subTest(reason=reason):
                for old in self.dir.iterdir():
                    old.unlink()
                if name:
                    (self.dir / name).write_text(text)
                with self.assertRaisesRegex(ValueError, reason):
                    tool.manifest(self.dir)
                self.assertFalse((self.dir / "manifest.json").exists())


if __name__ == "__main__":
    unittest.main()
