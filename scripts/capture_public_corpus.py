#!/usr/bin/env python3
"""Clean-room agy 1.6.4 corpus capture harness, deterministic scrubber, and privacy gate.

Stdlib Python 3 only. Never reads, lists, or copies any personal conversations store
under ~/.gemini/*/conversations/. In --live mode, creates a disposable HOME and symlinks
only agy's sign-in files from ~/.gemini/antigravity-cli.
"""

from __future__ import annotations

import argparse
import dataclasses
import getpass
import json
import os
import re
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import zipfile
import zlib
from pathlib import Path
from typing import Any

# A value still serialized as JSON, such as argumentsJson, writes a line break
# as backslash-n, and that n is a word character: it hides the start of whatever
# follows it from the patterns below. They are therefore also tried with the
# escapes decoded (the check) or from right after an escape (the scrubber), each
# time after the search of the text as it is, never in place of it.
JSON_ESCAPE_RE = re.compile(r"\\(?:[nrtfb]|u[0-9a-fA-F]{4})")
_AFTER_ESCAPE = r"(?:(?<=\\[nrtfb])|(?<=\\u[0-9a-fA-F]{4}))"

CANONICAL_UUID_PREFIX = "10000000-0000-4000-8000-00000000"
CANONICAL_UUID_RE = re.compile(r"^10000000-0000-4000-8000-00000000[0-9a-f]{4}$")
UUID_RE = re.compile(
    r"\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b"
)

ALLOWED_EMAIL_DOMAINS = {"example.com", "example.org", "example.test"}
EMAIL_RE = re.compile(r"\b([A-Za-z0-9._%+\-]+)@([A-Za-z0-9.\-]+\.[A-Za-z]{2,})\b")

# Match /home/<user> and /Users/<user> where <user> is not "fixture".
HOME_PATH_RE = re.compile(r"(?<![A-Za-z0-9_])/(?:home|Users)/([A-Za-z0-9._\-]+)")
CLEANROOM_WS_RE = re.compile(r"/tmp/agy-cleanroom-[A-Za-z0-9._\-]+/workspace")
CLEANROOM_HOME_RE = re.compile(r"/tmp/agy-cleanroom-[A-Za-z0-9._\-]+(?:/home)?")
TMP_HOME_RE = re.compile(r"/tmp/[A-Za-z0-9._\-]*cleanroom[A-Za-z0-9._\-]*")

# Private, LAN, and tailnet/CGNAT IPv4 ranges.
IPV4_RE = re.compile(r"\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b")
PRIVATE_HOST_RE = re.compile(
    r"\b[A-Za-z0-9][A-Za-z0-9\-]*(?:\.[A-Za-z0-9\-]+)*\.(?:ts\.net|tailnet|local|lan|home\.arpa|internal)\b",
    re.IGNORECASE,
)

# Real credential / token shapes (never allowed, even when syntheticSecrets is set,
# unless the matched value contains FAKE_TEST_).
SYNTHETIC_MARKER = "FAKE_TEST_"
REAL_SECRET_PATTERNS = [
    ("openai-or-anthropic-key", re.compile(r"\bsk-[A-Za-z0-9_\-]{16,}")),
    ("prefixed-api-key", re.compile(r"\b(?:sk|rk|pk)[_\-](?:live|test|ant|proj|or|svcacct|admin)[A-Za-z0-9_\-]{12,}")),
    ("github-classic-token", re.compile(r"\bgh[pousr]_[A-Za-z0-9]{16,}")),
    ("github-pat", re.compile(r"\bgithub_pat_[A-Za-z0-9_]{16,}")),
    ("gitlab-token", re.compile(r"\bgl(?:pat|dt|rt|cbt|ptt|soat)-[A-Za-z0-9_\-.]{16,}")),
    ("slack-token", re.compile(r"\bxox[a-z]-[A-Za-z0-9\-]{10,}")),
    ("aws-access-key", re.compile(r"\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z0-9]{16}\b")),
    ("google-api-key", re.compile(r"\bAIza[A-Za-z0-9_\-]{20,}")),
    ("google-oauth-token", re.compile(r"\bya29\.[A-Za-z0-9_\-]{16,}")),
    ("google-client-secret", re.compile(r"\bGOCSPX-[A-Za-z0-9_\-]{16,}")),
    ("google-refresh-token", re.compile(r"\b1//0[A-Za-z0-9_\-]{20,}")),
    ("npm-token", re.compile(r"\bnpm_[A-Za-z0-9]{20,}")),
    ("pypi-token", re.compile(r"\bpypi-[A-Za-z0-9_\-]{20,}")),
    ("hf-token", re.compile(r"\bhf_[A-Za-z0-9]{20,}")),
    ("tailscale-key", re.compile(r"\btskey-[A-Za-z0-9\-]{12,}")),
    ("jwt", re.compile(r"\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]*)?")),
    ("private-key-block", re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|$)|-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----", re.DOTALL)),
]

# Boilerplate JSON field names scrubbed identically across full.json and default.json.
SCRUB_EMPTY_LIST_KEYS = {
    "mendelExperimentIds",
    "mendel_experiment_ids",
    "experimentIds",
    "experiment_ids",
}
SCRUB_STRING_KEYS = {
    "projectId": "fixture-project",
    "project_id": "fixture-project",
    "cloudProjectId": "fixture-project",
    "googleCloudProject": "fixture-project",
    "accountEmail": "fixture@example.com",
    "account_email": "fixture@example.com",
    "userEmail": "fixture@example.com",
    "user_email": "fixture@example.com",
    "email": "fixture@example.com",
    "userName": "fixture",
    "user_name": "fixture",
    "username": "fixture",
    "hostname": "fixture-host",
    "hostName": "fixture-host",
    "machineId": "fixture-machine",
    "machine_id": "fixture-machine",
    "apiKey": "fixture-redacted",
    "api_key": "fixture-redacted",
    "oauthToken": "fixture-redacted",
    "oauth_token": "fixture-redacted",
    "accessToken": "fixture-redacted",
    "access_token": "fixture-redacted",
    "refreshToken": "fixture-redacted",
    "refresh_token": "fixture-redacted",
    "csrfToken": "fixture-redacted",
    "csrf_token": "fixture-redacted",
    "deviceId": "fixture-device",
    "device_id": "fixture-device",
    "sessionToken": "fixture-redacted",
    "sessionID": "0",
    "userId": "fixture-user",
    "user_id": "fixture-user",
    "gaiaId": "fixture-gaia",
    "gaia_id": "fixture-gaia",
    "ideVersion": "fixture-ide",
    "osUser": "fixture",
}
SCRUB_SYSTEM_PROMPT_RE = re.compile(
    r"(You are running on .*?machine|User's OS username: [^\n]+|Machine hostname: [^\n]+)",
    re.IGNORECASE,
)

# Hostnames too generic to scrub/flag as machine leaks (e.g., container defaults).
IGNORED_LOCAL_HOSTNAMES = {"localhost", "fixture-host", "sandbox", "container", "runner"}


def _is_sensitive_hostname(host: str) -> bool:
    return bool(host) and len(host) >= 3 and host.lower() not in IGNORED_LOCAL_HOSTNAMES


def _anchored_after_escape(pat: re.Pattern[str]) -> re.Pattern[str] | None:
    """Return pat starting right after a JSON escape instead of at its own boundary."""
    for boundary in (r"\b", r"(?<![A-Za-z0-9_])"):
        if pat.pattern.startswith(boundary):
            return re.compile(_AFTER_ESCAPE + pat.pattern[len(boundary):], pat.flags)
    return None


def _scrub_system_prompt(s: str) -> str:
    return SCRUB_SYSTEM_PROMPT_RE.sub("fixture environment", s)

# Env var prefixes stripped from clean-room agy subprocesses.
STRIP_ENV_PREFIXES = (
    "ANTHROPIC_",
    "OPENAI_",
    "GEMINI_",
    "GOOGLE_",
    "GH_",
    "GITHUB_",
    "GITLAB_",
    "AWS_",
    "AZURE_",
    "GCP_",
    "HF_",
    "NPM_",
    "PYPI_",
    "SLACK_",
    "INFISICAL_",
    "TAILSCALE_",
    "SSH_",
    "WU_",
)


@dataclasses.dataclass
class Exercise:
    slug: str
    prompt: str
    timeout_s: int = 90
    extra_args: tuple[str, ...] = ()
    notes: str = ""


DEFAULT_EXERCISES: tuple[Exercise, ...] = (
    Exercise(
        slug="dir-grep-read",
        prompt=(
            "Use list_directory on the current workspace, then grep_search for "
            "FIXTURE_NEEDLE, then read_file on hello.go and README.md. Reply with "
            "a single line naming the file and line containing FIXTURE_NEEDLE."
        ),
        notes="agy 1.6.4 live list_directory, grep_search, and read_file",
    ),
    Exercise(
        slug="skill-read",
        prompt=(
            "Use read_file to read .agents/skills/fixture-skill/SKILL.md and reply "
            "with its skill name only."
        ),
        notes="agy 1.6.4 live SKILL.md read_file",
    ),
    Exercise(
        slug="media-pdf-read",
        prompt=(
            "Use read_file on sample.png and sample.pdf (StartPage 1, EndPage 1, "
            "ContentLayers [\"page_text\"]). Summarize both in one short sentence."
        ),
        notes="agy 1.6.4 live image and PDF media read_file",
    ),
    Exercise(
        slug="workbook-csv-read",
        prompt=(
            "Use read_file on sample.xlsx (SheetIndex 1, VisibleCells \"A1:B2\") "
            "and sample.csv. Reply with the value in cell B2."
        ),
        notes="agy 1.6.4 live XLSX workbook and CSV read_file",
    ),
    Exercise(
        slug="web-search",
        prompt=(
            "Use search_web with query \"Go programming language official documentation\". "
            "Reply with one short line naming the top result title or URL."
        ),
        notes="agy 1.6.4 live search_web (read_url_content is not a builtin tool in agy 1.6.4 CLI)",
    ),
    Exercise(
        slug="ask-question-headless",
        prompt=(
            "Call the ask_question tool with a single non-multi-select question "
            "\"Which fixture fruit?\" and options [\"apples\", \"pears\"]. "
            "After the tool returns, reply briefly with what happened."
        ),
        notes="agy 1.6.4 live headless ask_question",
    ),
    Exercise(
        slug="edit-write-cmd",
        prompt=(
            "Use write_file to create notes.txt with \"first line\\n\", edit_file "
            "to replace \"first\" with \"second\", then run_command to run "
            "\"cat notes.txt\" and another run_command to run \"false\". "
            "Reply with \"done\"."
        ),
        notes="agy 1.6.4 live write_file, edit_file, done and failed run_command",
    ),
    Exercise(
        slug="schedule-task",
        prompt=(
            "Use schedule with DurationSeconds 1 and Prompt \"fixture timer done\" "
            "and then use manage_task with Action \"list\". Reply with \"scheduled\"."
        ),
        notes="agy 1.6.4 live schedule and manage_task",
    ),
    Exercise(
        slug="subagent-tree",
        prompt=(
            "Invoke one subagent using invoke_subagent to reply with the exact text "
            "\"subagent-fixture-ok\". Once it finishes, reply with its result."
        ),
        timeout_s=120,
        notes="agy 1.6.4 live invoke_subagent parent/child tree",
    ),
    Exercise(
        slug="cancel-timeout",
        prompt=(
            "Use run_command to execute \"python3 -c 'import time; time.sleep(30)'\" "
            "with WaitMsBeforeAsync 10000 and NotificationTimeoutSeconds 60."
        ),
        timeout_s=8,
        notes="agy 1.6.4 live headless timeout/cancel attempt",
    ),
)


def _png_chunk(tag: bytes, data: bytes) -> bytes:
    crc = zlib.crc32(tag + data) & 0xFFFFFFFF
    return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", crc)


def make_tiny_png(width: int = 4, height: int = 4) -> bytes:
    """Create a deterministic RGB PNG without external libraries."""
    sig = b"\x89PNG\r\n\x1a\n"
    ihdr = _png_chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0))
    rows = []
    for y in range(height):
        row = bytearray([0])  # filter type 0 (None)
        for x in range(width):
            row.extend((40 * x % 256, 60 * y % 256, 180))
        rows.append(bytes(row))
    idat = _png_chunk(b"IDAT", zlib.compress(b"".join(rows), level=9))
    iend = _png_chunk(b"IEND", b"")
    return sig + ihdr + idat + iend


def make_tiny_pdf(text: str = "Hello fixture PDF") -> bytes:
    """Create a deterministic minimal single-page PDF with valid xref offsets."""
    esc = text.replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")
    stream = f"BT /F1 14 Tf 36 100 Td ({esc}) Tj ET\n".encode("ascii")
    objects = [
        b"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
        b"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
        b"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 144] "
        b"/Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>\nendobj\n",
        b"4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
        f"5 0 obj\n<< /Length {len(stream)} >>\nstream\n".encode("ascii")
        + stream
        + b"endstream\nendobj\n",
    ]
    out = bytearray(b"%PDF-1.4\n")
    offsets = [0]
    for obj in objects:
        offsets.append(len(out))
        out.extend(obj)
    xref_pos = len(out)
    out.extend(f"xref\n0 {len(offsets)}\n0000000000 65535 f \n".encode("ascii"))
    for off in offsets[1:]:
        out.extend(f"{off:010d} 00000 n \n".encode("ascii"))
    out.extend(
        f"trailer\n<< /Size {len(offsets)} /Root 1 0 R >>\nstartxref\n{xref_pos}\n%%EOF\n".encode(
            "ascii"
        )
    )
    return bytes(out)


def make_tiny_xlsx(path: Path) -> None:
    """Write a minimal deterministic OOXML .xlsx workbook with one sheet."""
    content_types = (
        '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
        '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">'
        '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
        '<Default Extension="xml" ContentType="application/xml"/>'
        '<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>'
        '<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>'
        "</Types>"
    )
    rels = (
        '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
        '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">'
        '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>'
        "</Relationships>"
    )
    wb_rels = (
        '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
        '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">'
        '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>'
        "</Relationships>"
    )
    workbook = (
        '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
        '<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" '
        'xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">'
        '<sheets><sheet name="Summary" sheetId="1" r:id="rId1"/></sheets></workbook>'
    )
    sheet1 = (
        '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
        '<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">'
        "<sheetData>"
        '<row r="1"><c r="A1" t="inlineStr"><is><t>item</t></is></c>'
        '<c r="B1" t="inlineStr"><is><t>count</t></is></c></row>'
        '<row r="2"><c r="A2" t="inlineStr"><is><t>apples</t></is></c>'
        '<c r="B2"><v>42</v></c></row>'
        "</sheetData></worksheet>"
    )
    with zipfile.ZipFile(path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        for name, body in (
            ("[Content_Types].xml", content_types),
            ("_rels/.rels", rels),
            ("xl/_rels/workbook.xml.rels", wb_rels),
            ("xl/workbook.xml", workbook),
            ("xl/worksheets/sheet1.xml", sheet1),
        ):
            info = zipfile.ZipInfo(name, date_time=(2026, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            zf.writestr(info, body.encode("utf-8"))


def create_synthetic_workspace(ws: Path) -> None:
    """Populate a small self-contained public workspace."""
    ws.mkdir(parents=True, exist_ok=True)
    (ws / "hello.go").write_text(
        "package fixture\n\n// FIXTURE_NEEDLE lives on line 4.\nconst Needle = \"FIXTURE_NEEDLE\"\n",
        encoding="utf-8",
    )
    (ws / "README.md").write_text(
        "# Public Validation Fixture\n\nSynthetic workspace for clean-room agy capture.\n",
        encoding="utf-8",
    )
    skill_dir = ws / ".agents" / "skills" / "fixture-skill"
    skill_dir.mkdir(parents=True, exist_ok=True)
    (skill_dir / "SKILL.md").write_text(
        "---\nname: fixture-skill\ndescription: Small public fixture skill for validation captures.\n---\n\n"
        "# Fixture Skill\n\nReturn the skill name when asked.\n",
        encoding="utf-8",
    )
    (ws / "sample.png").write_bytes(make_tiny_png())
    (ws / "sample.pdf").write_bytes(make_tiny_pdf("Hello fixture PDF"))
    make_tiny_xlsx(ws / "sample.xlsx")
    (ws / "sample.csv").write_text("item,count\napples,42\npears,17\n", encoding="utf-8")


def build_clean_env(temp_home: Path, agy_bin: str) -> dict[str, str]:
    """Build a minimal environment stripped of personal tokens and configs."""
    env: dict[str, str] = {}
    for k, v in os.environ.items():
        if any(k.startswith(p) for p in STRIP_ENV_PREFIXES):
            continue
        if k in ("LANG", "LC_ALL", "TERM", "TZ"):
            env[k] = v
    agy_dir = str(Path(agy_bin).resolve().parent)
    env["PATH"] = f"{agy_dir}:/usr/local/bin:/usr/bin:/bin"
    env["HOME"] = str(temp_home)
    env["USER"] = "fixture"
    env["LOGNAME"] = "fixture"
    env["XDG_CONFIG_HOME"] = str(temp_home / ".config")
    env["XDG_DATA_HOME"] = str(temp_home / ".local" / "share")
    env["XDG_CACHE_HOME"] = str(temp_home / ".cache")
    env["XDG_STATE_HOME"] = str(temp_home / ".local" / "state")
    env["TMPDIR"] = str(temp_home / "tmp")
    for p in (
        env["XDG_CONFIG_HOME"],
        env["XDG_DATA_HOME"],
        env["XDG_CACHE_HOME"],
        env["XDG_STATE_HOME"],
        env["TMPDIR"],
    ):
        Path(p).mkdir(parents=True, exist_ok=True)
    return env


# Names under ~/.gemini/antigravity-cli that hold agy's sign-in. `agy login` in
# 1.6.4 writes the two "unified" files; other sign-ins wrote the first one.
SIGN_IN_FILES = (
    "antigravity-oauth-token",
    "antigravity-oauth-token-unified",
    "antigravity-oauth-token-unified-session",
)


def setup_cleanroom_home(temp_home: Path, *, symlink_oauth: bool) -> bool:
    """Prepare a disposable HOME with zero personal rules/skills/MCPs.

    When symlink_oauth is True, symlinks only the SIGN_IN_FILES that exist and
    returns whether there was one. Never reads or touches any conversations
    directory.
    """
    cli_dir = temp_home / ".gemini" / "antigravity-cli"
    cli_dir.mkdir(parents=True, exist_ok=True)
    if not symlink_oauth:
        return False
    linked = False
    for name in SIGN_IN_FILES:
        source = Path.home() / ".gemini" / "antigravity-cli" / name
        if not source.is_file():
            continue
        dst = cli_dir / name
        if not dst.exists() and not dst.is_symlink():
            os.symlink(source, dst)
        linked = True
    return linked


# The totals a trajectory envelope advertises for its paged lists.
TOTAL_KEYS = {
    "steps": "numTotalSteps",
    "generatorMetadata": "numTotalGeneratorMetadata",
    "executorMetadatas": "numTotalExecutorMetadata",
}


def _is_key(key: str, name: str) -> bool:
    """Match an envelope key as the Go reader does, ignoring case (lookupEnvelopeField)."""
    return len(key) == len(name) and key.casefold() == name.casefold()


# The totals and the lists they count; a continuation page names one list in the singular.
PAGED_KEYS = (*TOTAL_KEYS, "executorMetadata", *TOTAL_KEYS.values())


def _refuse_repeated_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """Refuse a total or list written twice alike, of which json would keep only the last."""
    seen: set[str] = set()
    for key, _ in pairs:
        if key in seen and any(_is_key(key, name) for name in PAGED_KEYS):
            raise RuntimeError(f"{key} is given more than once")
        seen.add(key)
    return dict(pairs)


def _post_json(
    base_url: str,
    method: str,
    payload: dict[str, Any],
    *,
    csrf_token: str = "",
    timeout: int = 30,
) -> dict[str, Any]:
    url = f"{base_url}/exa.language_server_pb.LanguageServerService/{method}"
    headers = {"Content-Type": "application/json"}
    if csrf_token:
        headers["x-codeium-csrf-token"] = csrf_token
    req = urllib.request.Request(
        url,
        data=json.dumps(payload).encode("utf-8"),
        headers=headers,
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode("utf-8"), object_pairs_hook=_refuse_repeated_keys)


def _fetch_trajectory(
    base_url: str, cascade_id: str, *, full: bool, csrf_token: str = ""
) -> dict[str, Any]:
    body: dict[str, Any] = {"cascadeId": cascade_id}
    if full:
        body["trajectoryVerbosity"] = "CLIENT_TRAJECTORY_VERBOSITY_FULL"
        body["disableRehydration"] = True
    resp = _post_json(base_url, "GetCascadeTrajectory", body, csrf_token=csrf_token)
    traj = resp.get("trajectory")
    if not isinstance(traj, dict):
        raise RuntimeError(f"GetCascadeTrajectory({cascade_id}, full={full}) missing trajectory object")
    # Fetch any truncated paged lists using the exact same continuation endpoints as agy-reader.
    for field, method, offset_key, resp_key in (
        ("steps", "GetCascadeTrajectorySteps", "stepOffset", "steps"),
        ("generatorMetadata", "GetCascadeTrajectoryGeneratorMetadata", "generatorMetadataOffset", "generatorMetadata"),
        ("executorMetadatas", "GetCascadeTrajectoryExecutorMetadatas", "executorMetadataOffset", "executorMetadata"),
    ):
        total_key = TOTAL_KEYS[field]
        for key, value in traj.items():
            if _is_key(key, field) and value is not None and not isinstance(value, list):
                raise RuntimeError(f"trajectory {key} is not a list for {cascade_id}")
        # An absent total says nothing about the list; zero says it is empty. The
        # accepted values are those of the Go reader (internal/daemon/recovery.go).
        spellings = [k for k in resp if _is_key(k, total_key)]
        if len(spellings) > 1:
            raise RuntimeError(f"{total_key} is given more than once for {cascade_id}")
        total = resp[spellings[0]] if spellings else None
        if total is None:
            continue
        if type(total) is not int or not 0 <= total <= 100000:
            raise RuntimeError(f"invalid {total_key}={total!r} for {cascade_id}")
        items = list(traj.get(field) or [])
        if len(items) > total:
            raise RuntimeError(f"{field} has {len(items)} items, more than {total_key}={total} for {cascade_id}")
        while len(items) < total:
            page_req: dict[str, Any] = {"cascadeId": cascade_id, offset_key: len(items)}
            if field == "steps" and full:
                page_req["trajectoryVerbosity"] = "CLIENT_TRAJECTORY_VERBOSITY_FULL"
                page_req["disableRehydration"] = True
            if field == "generatorMetadata":
                page_req["includeMessages"] = True
            page = _post_json(base_url, method, page_req, csrf_token=csrf_token)
            spellings = [k for k in page if _is_key(k, resp_key)]
            if len(spellings) > 1:
                raise RuntimeError(f"{method} gave {resp_key} more than once for {cascade_id}")
            chunk = (page[spellings[0]] if spellings else None) or []
            if not isinstance(chunk, list):
                raise RuntimeError(f"{method} gave {resp_key} that is not a list for {cascade_id}")
            if not chunk or len(chunk) > total - len(items):
                raise RuntimeError(
                    f"{method} returned invalid page length {len(chunk)} at offset {len(items)} of {total} for {cascade_id}"
                )
            items.extend(chunk)
        if items:
            traj[field] = items
    return traj


def _wait_for_server_info(
    temp_home: Path,
    log_paths: list[Path],
    proc: subprocess.Popen[bytes],
    timeout_s: float = 25.0,
) -> tuple[int, str]:
    srv_json = temp_home / ".gemini" / "antigravity-cli" / "daemon" / "cli-server.json"
    port_re = re.compile(r"Language server listening on random port at (\d+) for HTTP")
    deadline = time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            raise RuntimeError(f"clean-room agy server exited early with code {proc.returncode}")
        if srv_json.is_file():
            try:
                info = json.loads(srv_json.read_text(encoding="utf-8"))
                port = int(info.get("port", 0) or 0)
                token = str(info.get("csrfToken", "") or "")
                if port > 0:
                    return port, token
            except (json.JSONDecodeError, ValueError, OSError):
                pass
        for lp in log_paths:
            if lp.is_file():
                text = lp.read_text(encoding="utf-8", errors="replace")
                m = port_re.search(text)
                if m and srv_json.is_file():
                    continue
        time.sleep(0.2)
    raise RuntimeError("timed out waiting for clean-room cli-server.json")


def _discover_cleanroom_cascades(temp_home: Path) -> list[str]:
    """List conversation IDs solely inside the disposable temp_home store."""
    conv_dir = temp_home / ".gemini" / "antigravity-cli" / "conversations"
    if not conv_dir.is_dir():
        return []
    return sorted(p.stem for p in conv_dir.glob("*.db") if p.is_file())


def _write_private_text(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    try:
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fd = -1
            fh.write(text)
    finally:
        if fd >= 0:
            os.close(fd)


def run_live_capture(
    out_dir: Path,
    *,
    keep_raw: Path | None = None,
    exercises: tuple[Exercise, ...] = DEFAULT_EXERCISES,
    agy_bin: str | None = None,
    timeout_override: int | None = None,
    id_start: int = 1,
) -> dict[str, Any]:
    """Run scripted clean-room agy exercises and capture scrubbed full/default pairs."""
    agy = agy_bin or shutil.which("agy")
    if not agy:
        raise RuntimeError("agy binary not found on PATH")

    with tempfile.TemporaryDirectory(prefix="agy-cleanroom-") as td:
        root = Path(td)
        temp_home = root / "home"
        workspace = root / "workspace"
        create_synthetic_workspace(workspace)

        if not setup_cleanroom_home(temp_home, symlink_oauth=True):
            raise RuntimeError("no sign-in file in ~/.gemini/antigravity-cli; sign in to agy first")

        raw_dir = keep_raw if keep_raw is not None else (root / "raw")
        if not raw_dir.exists():
            raw_dir.mkdir(parents=True, mode=0o700)

        env = build_clean_env(temp_home, agy)
        # agy 1.6.4 looks for the "unified" sign-in files only in an SSH session.
        # Without this placeholder it says that authentication is required.
        if not (temp_home / ".gemini" / "antigravity-cli" / SIGN_IN_FILES[0]).exists():
            env["SSH_CONNECTION"] = "127.0.0.1 1 127.0.0.1 22"
        seen_ids: set[str] = set()
        exercise_results: list[dict[str, Any]] = []
        id_to_slug: dict[str, str] = {}

        for idx, ex in enumerate(exercises, start=1):
            log_path = root / f"ex-{idx}-{ex.slug}.log"
            t_out = timeout_override if timeout_override is not None else ex.timeout_s
            cmd = [
                agy,
                "-p",
                ex.prompt,
                "--dangerously-skip-permissions",
                "--no-server",
                "--print-timeout",
                f"{t_out}s",
                "--log-file",
                str(log_path),
                *ex.extra_args,
            ]
            t0 = time.monotonic()
            proc = subprocess.run(
                cmd,
                cwd=str(workspace),
                env=env,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                timeout=t_out + 45,
                check=False,
            )
            elapsed = round(time.monotonic() - t0, 2)
            now_ids = set(_discover_cleanroom_cascades(temp_home))
            new_ids = sorted(now_ids - seen_ids)
            seen_ids = now_ids
            for sub_i, cid in enumerate(new_ids):
                suffix = "" if sub_i == 0 else f"-child-{sub_i}"
                id_to_slug[cid] = f"live-{ex.slug}{suffix}"
            exercise_results.append(
                {
                    "slug": ex.slug,
                    "returncode": proc.returncode,
                    "elapsedSeconds": elapsed,
                    "newCascadeIds": new_ids,
                    "stderrTail": (proc.stderr or "")[-400:],
                    "notes": ex.notes,
                }
            )

        all_ids = sorted(seen_ids)
        if not all_ids:
            return {
                "captured": 0,
                "exercises": exercise_results,
                "error": "no conversations persisted in clean-room store",
            }

        srv_log = root / "cleanroom-server.log"
        default_log = temp_home / ".gemini" / "antigravity-cli" / "cli.log"
        srv_proc = subprocess.Popen(
            [agy, "--log-file", str(srv_log), "server", "run"],
            cwd=str(workspace),
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )
        try:
            port, csrf_token = _wait_for_server_info(
                temp_home, [srv_log, default_log], srv_proc, timeout_s=25.0
            )
            base_url = f"http://127.0.0.1:{port}"
            captured_slugs: set[str] = set()
            for cid in all_ids:
                _post_json(base_url, "LoadTrajectory", {"cascadeId": cid}, csrf_token=csrf_token)
                full = _fetch_trajectory(base_url, cid, full=True, csrf_token=csrf_token)
                default = _fetch_trajectory(base_url, cid, full=False, csrf_token=csrf_token)
                slug = id_to_slug.get(cid, f"live-{cid[:8]}")
                captured_slugs.add(slug)
                cdir = raw_dir / slug
                cdir.mkdir(parents=True, exist_ok=True, mode=0o700)
                os.chmod(cdir, 0o700)
                _write_private_text(cdir / "full.json", json.dumps(full, indent=1) + "\n")
                _write_private_text(cdir / "default.json", json.dumps(default, indent=1) + "\n")
        finally:
            srv_proc.terminate()
            try:
                srv_proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                srv_proc.kill()
                srv_proc.wait(timeout=5)

        scrub_summary = scrub_directory(
            raw_dir,
            out_dir,
            id_start=id_start,
            workspace_paths=[str(workspace)],
            home_paths=[str(temp_home), str(root)],
            only_slugs=captured_slugs,
        )
        return {
            "captured": len(all_ids),
            "exercises": exercise_results,
            "scrub": scrub_summary,
        }


class Scrubber:
    """Deterministic scrubber keeping full.json and default.json mutually consistent."""

    def __init__(
        self,
        *,
        id_start: int = 1,
        workspace_paths: list[str] | None = None,
        home_paths: list[str] | None = None,
        allow_synthetic_secrets: bool = False,
    ) -> None:
        self.next_id = id_start
        self.uuid_map: dict[str, str] = {}
        self.workspace_paths = sorted(
            {p.rstrip("/") for p in (workspace_paths or []) if p}, key=len, reverse=True
        )
        real_home = str(Path.home()).rstrip("/")
        cur_user = getpass.getuser()
        extra_homes = {real_home, f"/home/{cur_user}", f"/Users/{cur_user}"}
        for hp in home_paths or []:
            if hp:
                extra_homes.add(hp.rstrip("/"))
        self.home_paths = sorted((h for h in extra_homes if h and h != "/home/fixture"), key=len, reverse=True)
        self.local_hostname = socket.gethostname()
        self.allow_synthetic_secrets = allow_synthetic_secrets

    def map_uuid(self, raw: str) -> str:
        low = raw.lower()
        if low in self.uuid_map:
            return self.uuid_map[low]
        mapped = f"{CANONICAL_UUID_PREFIX}{self.next_id:04x}"
        self.next_id += 1
        if self.next_id > 0xFFFF:
            raise ValueError("canonical UUID space exhausted")
        self.uuid_map[low] = mapped
        return mapped

    def scrub_string(self, s: str) -> str:
        out = s
        for wp in self.workspace_paths:
            out = out.replace(wp, "/workspace/fixture")
        out = CLEANROOM_WS_RE.sub("/workspace/fixture", out)
        for hp in self.home_paths:
            out = out.replace(hp, "/home/fixture")
        out = CLEANROOM_HOME_RE.sub("/home/fixture", out)
        out = TMP_HOME_RE.sub("/home/fixture", out)
        # Each rule is applied here as it is met. The second round below repeats
        # them from right after an escape: run last, it can only add to the first.
        rules: list[tuple[re.Pattern[str], Any]] = []

        def apply(pat: re.Pattern[str], repl: Any) -> None:
            nonlocal out
            rules.append((pat, repl))
            out = pat.sub(repl, out)

        apply(HOME_PATH_RE, lambda m: m.group(0) if m.group(1) == "fixture" else "/home/fixture")
        apply(
            EMAIL_RE,
            lambda m: m.group(0) if m.group(2).lower() in ALLOWED_EMAIL_DOMAINS else "fixture@example.com",
        )
        apply(PRIVATE_HOST_RE, "fixture.example.test")
        if _is_sensitive_hostname(self.local_hostname):
            apply(re.compile(rf"\b{re.escape(self.local_hostname)}\b"), "fixture-host")
        apply(IPV4_RE, self._scrub_ip)
        out = _scrub_system_prompt(out)
        for _, pat in REAL_SECRET_PATTERNS:
            apply(
                pat,
                lambda m: m.group(0)
                if (self.allow_synthetic_secrets and SYNTHETIC_MARKER in m.group(0))
                else "fixture-redacted",
            )
        apply(UUID_RE, lambda m: self.map_uuid(m.group(0)))
        for pat, repl in rules:
            anchored = _anchored_after_escape(pat)
            if anchored:
                out = anchored.sub(repl, out)
        return out

    @staticmethod
    def _scrub_ip(m: re.Match[str]) -> str:
        octets = [int(m.group(i)) for i in range(1, 5)]
        if any(o > 255 for o in octets):
            return m.group(0)
        a, b = octets[0], octets[1]
        if (a == 127 and b == 0) or (a == 192 and b == 0 and octets[2] == 2):
            return m.group(0)
        if (a == 198 and b == 51 and octets[2] == 100) or (a == 203 and b == 0 and octets[2] == 113):
            return m.group(0)
        if (
            a == 10
            or (a == 192 and b == 168)
            or (a == 172 and 16 <= b <= 31)
            or (a == 100 and 64 <= b <= 127)
        ):
            return "192.0.2.1"
        return m.group(0)

    def scrub_value(self, val: Any, key: str | None = None) -> Any:
        if key in SCRUB_EMPTY_LIST_KEYS and isinstance(val, list):
            return []
        if key in SCRUB_STRING_KEYS and isinstance(val, str):
            if self.allow_synthetic_secrets and SYNTHETIC_MARKER in val:
                return val
            return SCRUB_STRING_KEYS[key]
        if isinstance(val, str):
            # Scrub embedded argumentsJson via string replacement so key order and
            # whitespace match completeness.VerifyResponses verbatim.
            return self.scrub_string(val)
        if isinstance(val, list):
            return [self.scrub_value(item) for item in val]
        if isinstance(val, dict):
            return {
                self.scrub_string(k): self.scrub_value(v, k)
                for k, v in val.items()
                if not (k in SCRUB_EMPTY_LIST_KEYS and isinstance(v, list))
            }
        return val

    def scrub_pair(self, full_obj: dict[str, Any], default_obj: dict[str, Any]) -> tuple[dict[str, Any], dict[str, Any]]:
        """Scrub a full/default pair sharing one UUID mapping, seeding cascadeId first."""
        cid = full_obj.get("cascadeId") or default_obj.get("cascadeId")
        if isinstance(cid, str) and UUID_RE.fullmatch(cid):
            self.map_uuid(cid)
        return self.scrub_value(full_obj), self.scrub_value(default_obj)


def _iter_strings(obj: Any, path: str = "$"):
    if isinstance(obj, str):
        yield path, obj
    elif isinstance(obj, list):
        for i, item in enumerate(obj):
            yield from _iter_strings(item, f"{path}[{i}]")
    elif isinstance(obj, dict):
        for k, v in obj.items():
            yield f"{path}.<key>", k
            yield from _iter_strings(v, f"{path}.{k}")


def _fields(obj: Any, name: str) -> list[Any]:
    """Every value of obj whose key spells name in any case, in the order they are written."""
    return [v for k, v in obj.items() if _is_key(k, name)] if isinstance(obj, dict) else []


def _items(obj: Any, name: str) -> list[Any]:
    """The elements of every list that obj holds under name."""
    return [item for value in _fields(obj, name) if isinstance(value, list) for item in value]


# The parts of daemon.PlannerResponse that make a reply: a dict is a struct, a list a slice.
_TEXT = {"text": str}
_PARTS = {"content": [{"text": _TEXT}]}
_PLANNER = {"steps": [{"content": _PARTS, "modelOutput": _PARTS, "text": _TEXT}]}


def _decode(shape: Any, old: Any, value: Any) -> Any:
    """Decode value onto old as Go does when a later spelling of a key names the same field.

    A struct merges, and null clears it. A list is (length, elements): a later one
    merges into the elements an earlier one left, even past a shorter list between
    them, while an empty list or null drops them. A value of the wrong type, and
    a null string or element, changes nothing.
    """
    if shape is str:
        return value if isinstance(value, str) else old
    if value is None or (isinstance(shape, list) and value == []):
        return None
    if isinstance(shape, list):
        if not isinstance(value, list):
            return old
        items = list(old[1]) if old else []
        items += [None] * (len(value) - len(items))
        for i, item in enumerate(value):
            if item is not None:
                items[i] = _decode(shape[0], items[i], item)
        return len(value), items
    if not isinstance(value, dict):
        return old
    out = dict(old or {})
    for key, item in value.items():
        for name, field in shape.items():
            if _is_key(key, name):
                out[name] = _decode(field, out.get(name), item)
    return out


def _elements(decoded: Any) -> list[Any]:
    return [item or {} for item in decoded[1][: decoded[0]]] if decoded else []


def _iter_split_replies(obj: Any):
    """Yield each reply saved in several text pieces, joined as the reader shows it.

    A value cut between two pieces is in none of the strings on its own. The
    order is that of PlannerResponse.ReplyText in internal/daemon/types.go. Only
    a plannerResponse field of a step is a reply: a tool argument may have the
    same name and any shape. Keys match in any case, as the reader matches them.
    """
    if not isinstance(obj, dict):
        return
    # A saved response holds its steps at the top or under "trajectory".
    for prefix, holders in (("$", [obj]), ("$.trajectory", _fields(obj, "trajectory"))):
        steps = [step for holder in holders for step in _items(holder, "steps")]
        for n, step in enumerate(steps):
            planner = None
            for value in _fields(step, "plannerResponse"):
                planner = _decode(_PLANNER, planner, value)
            for i, reply in enumerate(_elements((planner or {}).get("steps"))):
                holders = []
                for name in ("content", "modelOutput"):
                    holders += _elements((reply.get(name) or {}).get("content"))
                holders.append(reply)
                texts = ((holder.get("text") or {}).get("text") for holder in holders)
                pieces = [p for p in texts if p is not None]
                if len(pieces) > 1:
                    yield f"{prefix}.steps[{n}].plannerResponse.steps[{i}]<joined>", "".join(pieces)


def _is_private_or_tailnet_ip(match: re.Match[str]) -> bool:
    octets = [int(match.group(i)) for i in range(1, 5)]
    if any(o > 255 for o in octets):
        return False
    a, b, c, _ = octets
    # Allow loopback and RFC 5737 documentation blocks.
    if (a == 127 and b == 0 and c == 0) or (a == 0 and b == 0 and c == 0):
        return False
    if (a, b, c) in {(192, 0, 2), (198, 51, 100), (203, 0, 113)}:
        return False
    return (
        a == 10
        or (a == 192 and b == 168)
        or (a == 172 and 16 <= b <= 31)
        or (a == 100 and 64 <= b <= 127)
    )


def check_privacy_text(
    text: str,
    *,
    allow_synthetic_secrets: bool = False,
    label: str = "<input>",
    forbidden_tokens: tuple[str, ...] = (),
) -> list[str]:
    """Check raw text for private paths, hosts, IPs, emails, secrets, and bad UUIDs.

    The text is searched as it is, and again with its JSON escapes decoded to
    line breaks.
    """
    options: dict[str, Any] = {
        "allow_synthetic_secrets": allow_synthetic_secrets,
        "label": label,
        "forbidden_tokens": forbidden_tokens,
    }
    issues = _search_privacy(text, **options)
    decoded = JSON_ESCAPE_RE.sub("\n", text)
    if decoded != text:
        issues += [i for i in _search_privacy(decoded, **options) if i not in issues]
    return issues


def _search_privacy(
    text: str,
    *,
    allow_synthetic_secrets: bool,
    label: str,
    forbidden_tokens: tuple[str, ...],
) -> list[str]:
    issues: list[str] = []
    for m in HOME_PATH_RE.finditer(text):
        if m.group(1) != "fixture":
            issues.append(f"{label}: real home path {m.group(0)!r}")
    for m in PRIVATE_HOST_RE.finditer(text):
        issues.append(f"{label}: private/tailnet hostname {m.group(0)!r}")
    host = socket.gethostname()
    if _is_sensitive_hostname(host):
        if re.search(rf"\b{re.escape(host)}\b", text):
            issues.append(f"{label}: local hostname {host!r}")
    for tok in forbidden_tokens:
        if tok and tok in text:
            issues.append(f"{label}: forbidden token {tok!r}")
    for m in IPV4_RE.finditer(text):
        if _is_private_or_tailnet_ip(m):
            issues.append(f"{label}: private/tailnet IP {m.group(0)!r}")
    for m in EMAIL_RE.finditer(text):
        if m.group(2).lower() not in ALLOWED_EMAIL_DOMAINS:
            issues.append(f"{label}: non-example email {m.group(0)!r}")
    for name, pat in REAL_SECRET_PATTERNS:
        for m in pat.finditer(text):
            val = m.group(0)
            if allow_synthetic_secrets and SYNTHETIC_MARKER in val:
                continue
            issues.append(f"{label}: secret pattern ({name})")
    for m in UUID_RE.finditer(text):
        u = m.group(0)
        if not CANONICAL_UUID_RE.fullmatch(u):
            issues.append(f"{label}: non-canonical UUID {u!r}")
    return issues


def check_privacy_json(
    obj: Any,
    *,
    allow_synthetic_secrets: bool = False,
    label: str = "<input>",
    forbidden_tokens: tuple[str, ...] = (),
) -> list[str]:
    issues: list[str] = []
    try:
        for path, s in (*_iter_strings(obj), *_iter_split_replies(obj)):
            issues.extend(
                check_privacy_text(
                    s,
                    allow_synthetic_secrets=allow_synthetic_secrets,
                    label=f"{label}:{path}",
                    forbidden_tokens=forbidden_tokens,
                )
            )
    except Exception as error:
        # What could not be checked is refused, whatever stopped the check.
        issues.append(f"{label}: could not be checked ({type(error).__name__})")
    return issues


def _unflagged_marker_issues(text: str, label: str) -> list[str]:
    """Refuse planted secrets in a file that no syntheticSecrets case lists.

    The MCP redaction test loads only flagged cases, so without this a planted
    value that matches no credential pattern drops out of that test unnoticed.
    """
    if SYNTHETIC_MARKER not in text:
        return []
    return [f"{label}: holds {SYNTHETIC_MARKER} values but no case sets syntheticSecrets for it"]


def _documents(text: str):
    """Yield each JSON document of the text in turn; raise ValueError where one is not JSON."""
    decoder, end = json.JSONDecoder(), 0
    while (start := re.compile(r"[ \t\r\n]*").match(text, end).end()) < len(text):
        value, end = decoder.raw_decode(text, start)
        yield value


def _with_decoded(text: str, docs: list[Any]) -> str:
    """Add to the text each decoded string and joined reply, for a marker escaped or cut in two."""
    found = [s for doc in docs for _, s in (*_iter_strings(doc), *_iter_split_replies(doc))]
    return "\n".join([text, *found])


def check_privacy_corpus(corpus_dir: Path) -> list[str]:
    """Validate every JSON case listed in manifest.json against the privacy gate."""
    manifest_path = corpus_dir / "manifest.json"
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    issues: list[str] = []
    checked_files: set[Path] = set()
    issues.extend(check_privacy_json(manifest, label="manifest.json"))
    checked_files.add(manifest_path.resolve())
    for case in manifest.get("cases", []):
        allow_syn = bool(case.get("syntheticSecrets"))
        slug = case.get("slug", "<unknown>")
        cid = case.get("id", "")
        if not CANONICAL_UUID_RE.fullmatch(cid):
            issues.append(f"{slug}: manifest id {cid!r} is not canonical")
        for key in ("fullFile", "defaultFile"):
            rel = case.get(key)
            if not rel:
                continue
            fpath = corpus_dir / rel
            checked_files.add(fpath.resolve())
            raw = fpath.read_text(encoding="utf-8")
            try:
                docs = list(_documents(raw))
                searched = raw if allow_syn else _with_decoded(raw, docs)
            except (ValueError, RecursionError) as error:
                issues.append(f"{rel}: could not be checked ({type(error).__name__})")
                continue
            if not docs:
                issues.append(f"{rel}: could not be checked (empty)")
                continue
            if not allow_syn:
                issues.extend(_unflagged_marker_issues(searched, rel))
            for obj in docs:
                issues.extend(
                    check_privacy_json(obj, allow_synthetic_secrets=allow_syn, label=rel)
                )
                if key == "defaultFile" and case.get("expectedVerdict") in ("verified", "verified-source-only"):
                    found = obj.get("cascadeId") if isinstance(obj, dict) else None
                    if found != cid:
                        issues.append(f"{rel}: cascadeId {found!r} != manifest id {cid!r}")
        bin_rel = case.get("binaryFile")
        if bin_rel:
            bpath = corpus_dir / bin_rel
            checked_files.add(bpath.resolve())
            bin_text = bpath.read_bytes().decode("utf-8", errors="ignore")
            if not allow_syn:
                issues.extend(_unflagged_marker_issues(bin_text, bin_rel))
            issues.extend(
                check_privacy_text(
                    bin_text,
                    allow_synthetic_secrets=allow_syn,
                    label=bin_rel,
                )
            )
    # Also scan every unregistered file present under corpus_dir.
    for extra in sorted(corpus_dir.rglob("*")):
        if not extra.is_file() or extra.resolve() in checked_files:
            continue
        rel = extra.relative_to(corpus_dir).as_posix()
        text = extra.read_bytes().decode("utf-8", errors="ignore")
        issues.extend(check_privacy_text(text, allow_synthetic_secrets=False, label=rel))
        docs: list[Any] = []
        searched = text
        try:
            for obj in _documents(text):
                docs.append(obj)
                for path, reply in _iter_split_replies(obj):
                    issues.extend(check_privacy_text(reply, label=f"{rel}:{path}"))
        except ValueError:
            pass  # from here on not JSON, so no more replies in pieces
        except Exception as error:
            issues.append(f"{rel}: could not be checked ({type(error).__name__})")
        try:
            searched = _with_decoded(text, docs)
        except Exception as error:
            issues.append(f"{rel}: could not be checked ({type(error).__name__})")
        issues.extend(_unflagged_marker_issues(searched, rel))
    return issues


def scrub_directory(
    input_dir: Path,
    out_dir: Path,
    *,
    id_start: int = 1,
    workspace_paths: list[str] | None = None,
    home_paths: list[str] | None = None,
    allow_synthetic_secrets: bool = False,
    only_slugs: set[str] | None = None,
) -> dict[str, Any]:
    """Scrub all {full,default}.json pairs (or audit-sweep --save-full layout) into out_dir."""
    out_dir.mkdir(parents=True, exist_ok=True)
    pairs: list[tuple[str, Path, Path]] = []
    if (input_dir / "full.json").is_file() and (input_dir / "default.json").is_file():
        pairs.append((input_dir.resolve().name, input_dir / "full.json", input_dir / "default.json"))
    elif (input_dir / "corpus").is_dir() and (input_dir / "full").is_dir():
        corpus_dir = input_dir / "corpus"
        full_dir = input_dir / "full"
        manifest_path = input_dir / "manifest.json"
        corpus_ids = {p.name.removesuffix(".trajectory.json") for p in corpus_dir.glob("*.trajectory.json")}
        full_ids = {p.name.removesuffix(".full.json") for p in full_dir.glob("*.full.json")}
        # A sweep that failed part way lists only the sessions that succeeded, so
        # the list alone would drop the failed one without a word.
        if not manifest_path.is_file():
            raise RuntimeError(
                f"refusing audit-sweep folder without manifest.json under {input_dir}: it records no readerSync, "
                "so nothing says these conversations were verified; rerun the sweep"
            )
        sweep = json.loads(manifest_path.read_text(encoding="utf-8"))
        if sweep.get("complete") is not True or sweep.get("failedId"):
            raise RuntimeError(f"refusing incomplete audit-sweep manifest under {input_dir}; rerun the sweep")
        sessions = sweep.get("sessions")
        if not isinstance(sessions, list):
            raise RuntimeError(f"invalid audit-sweep manifest sessions under {input_dir}")
        file_ids = []
        unverified = []
        for s in sessions:
            fid = s.get("fileId") if isinstance(s, dict) else None
            if not isinstance(fid, str) or not fid:
                raise RuntimeError(f"invalid audit-sweep session entry under {input_dir}")
            file_ids.append(fid)
            if s.get("readerSync") != "verified":
                state = s.get("readerSync") or "no state"
                unverified.append(f"{fid} ({state}: {s.get('readerSyncReason') or 'no reason'})")
        if unverified:
            raise RuntimeError(
                f"refusing audit-sweep under {input_dir}, conversations not verified: " + "; ".join(unverified)
            )
        if "selected" in sweep and sweep["selected"] != len(set(file_ids)):
            raise RuntimeError(
                f"audit-sweep manifest selected={sweep['selected']} disagrees with "
                f"{len(set(file_ids))} sessions under {input_dir}"
            )
        expected_ids = set(file_ids)
        unmatched = sorted((corpus_ids ^ expected_ids) | (full_ids ^ expected_ids))
        if unmatched:
            raise RuntimeError(
                f"incomplete audit-sweep --save-full pair or unlisted file under {input_dir}: "
                + ", ".join(unmatched)
            )
        for fid in file_ids:
            def_p = corpus_dir / f"{fid}.trajectory.json"
            full_p = full_dir / f"{fid}.full.json"
            pairs.append((fid, full_p, def_p))
    else:
        for child in sorted(input_dir.iterdir()):
            if child.is_dir() and (child / "full.json").is_file() and (child / "default.json").is_file():
                pairs.append((child.name, child / "full.json", child / "default.json"))
    if only_slugs is not None:
        if missing := only_slugs - {p[0] for p in pairs}:
            raise RuntimeError(f"no pair under {input_dir} is named: " + ", ".join(sorted(missing)))
        pairs = [p for p in pairs if p[0] in only_slugs]
    if not pairs:
        raise RuntimeError(f"no full/default fixture pairs found under {input_dir}")
    scrubber = Scrubber(
        id_start=id_start,
        workspace_paths=workspace_paths,
        home_paths=home_paths,
        allow_synthetic_secrets=allow_synthetic_secrets,
    )
    results = []
    seen_out_slugs: set[str] = set()
    for slug, full_p, def_p in pairs:
        full_obj = json.loads(full_p.read_text(encoding="utf-8"))
        def_obj = json.loads(def_p.read_text(encoding="utf-8"))
        s_full, s_def = scrubber.scrub_pair(full_obj, def_obj)
        base_slug = scrubber.scrub_string(slug)
        if UUID_RE.fullmatch(slug):
            base_slug = scrubber.map_uuid(slug)
        out_slug = base_slug
        suffix = 2
        while out_slug in seen_out_slugs:
            out_slug = f"{base_slug}-{suffix}"
            suffix += 1
        seen_out_slugs.add(out_slug)
        issues = check_privacy_json(
            s_full, allow_synthetic_secrets=allow_synthetic_secrets, label=f"{out_slug}/full.json"
        ) + check_privacy_json(
            s_def, allow_synthetic_secrets=allow_synthetic_secrets, label=f"{out_slug}/default.json"
        )
        if issues:
            raise RuntimeError(f"privacy gate refused scrubbed case {out_slug}:\n" + "\n".join(issues[:20]))
        dst = out_dir / out_slug
        dst.mkdir(parents=True, exist_ok=False)
        (dst / "full.json").write_text(json.dumps(s_full, indent=1) + "\n", encoding="utf-8")
        (dst / "default.json").write_text(json.dumps(s_def, indent=1) + "\n", encoding="utf-8")
        results.append({"slug": out_slug, "id": s_full.get("cascadeId", "")})
    return {"cases": results, "uuidCount": len(scrubber.uuid_map)}


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    mode = ap.add_mutually_exclusive_group(required=True)
    mode.add_argument("--live", action="store_true", help="Run clean-room agy capture.")
    mode.add_argument("--scrub", type=Path, help="Offline scrub input directory.")
    mode.add_argument("--check-privacy", type=Path, help="Validate privacy gate on corpus dir.")
    ap.add_argument("--out", type=Path, help="Output directory (for --live or --scrub).")
    ap.add_argument("--keep-raw", type=Path, help="Optional directory to retain un-scrubbed live captures.")
    ap.add_argument("--id-start", type=int, default=1, help="Starting index for canonical UUID allocation.")
    ap.add_argument("--workspace-path", action="append", default=[], help="Extra workspace path to scrub.")
    ap.add_argument("--allow-synthetic-secrets", action="store_true", help="Allow FAKE_TEST_ tokens.")
    ap.add_argument("--timeout", type=int, default=None, help="Override per-exercise timeout in seconds.")
    ap.add_argument("--only", action="append", default=[], help="Only the named exercise or, with --scrub, the named conversation.")
    args = ap.parse_args(argv)

    if args.check_privacy is not None:
        issues = check_privacy_corpus(args.check_privacy)
        if issues:
            for item in issues:
                print(f"PRIVACY VIOLATION: {item}", file=sys.stderr)
            return 1
        print("privacy check: ok (0 issues)")
        return 0

    if args.out is None:
        ap.error("--out is required with --live or --scrub")

    if args.scrub is not None:
        try:
            summary = scrub_directory(
                args.scrub,
                args.out,
                id_start=args.id_start,
                workspace_paths=args.workspace_path,
                allow_synthetic_secrets=args.allow_synthetic_secrets,
                only_slugs=set(args.only) or None,
            )
        except RuntimeError as error:
            print(f"scrub failed: {error}", file=sys.stderr)
            return 1
        print(json.dumps(summary, indent=2))
        return 0

    selected = DEFAULT_EXERCISES
    if args.only:
        want = set(args.only)
        selected = tuple(e for e in DEFAULT_EXERCISES if e.slug in want)
        if missing := want - {e.slug for e in selected}:
            ap.error("no exercise is named: " + ", ".join(sorted(missing)))
    try:
        summary = run_live_capture(
            args.out,
            keep_raw=args.keep_raw,
            exercises=selected,
            timeout_override=args.timeout,
            id_start=args.id_start,
        )
    except RuntimeError as error:
        print(f"capture failed: {error}", file=sys.stderr)
        return 1
    print(json.dumps(summary, indent=2))
    return 0 if summary.get("captured", 0) > 0 else 1


if __name__ == "__main__":
    raise SystemExit(main())
