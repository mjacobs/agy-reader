#!/usr/bin/env python3
"""Prepare the evidence that goes to a reviewer with a compatibility report.

  review_evidence.py calls RESPONSE.json...
      List the prompts and tool calls of exercise conversations, from their
      saved ordinary responses. Give it only conversations made for the
      release exercise: it prints their prompts and arguments.
  review_evidence.py clean < OUTPUT
      Copy a check's output with this home folder shortened to ~ and each
      conversation ID replaced by a number.
  review_evidence.py manifest DIRECTORY
      Write DIRECTORY/manifest.json for `wu review --evidence-manifest`, naming
      every other file there. Refuses a file whose name or text still holds this
      home folder or a conversation ID, and anything wu would not accept.

See skills/agy-release-update/SKILL.md, "Save the output behind each claim".
"""

import hashlib
import json
import pathlib
import re
import sys

UUID = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}", re.IGNORECASE)
FORMAT = "wu-review-evidence/1"
MAX_FILES, MAX_BYTES = 16, 5_000_000  # wu's limits; the bytes include the manifest
CONTROL = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]")
# A step without a saved call still names its input in another field.
NOT_INPUT = {"type", "status", "metadata", "error", "plannerResponse", "systemMessage", "userInput",
             "checkpoint", "customExtensions"}
OUTPUT = re.compile("output|result|content|stdout|stderr|response", re.IGNORECASE)
NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,94}\.(?:json|md|txt|csv)")


def home_pattern():
    """Match the home folder with any of its characters percent-encoded."""
    def either(char):
        encoded = "".join(f"%{byte:02x}" for byte in char.encode())
        return f"(?:{re.escape(char)}|(?i:{encoded}))"
    return re.compile("".join(map(either, str(pathlib.Path.home()))))


def shown_input(step):
    """The plain fields of a step's own payload, without what the tool returned."""
    shown = {}
    for name, payload in step.items():
        if name not in NOT_INPUT and isinstance(payload, dict):
            shown[name] = {key: value for key, value in payload.items()
                           if not isinstance(value, (dict, list)) and not OUTPUT.search(key)}
    return shown


def clean(text, ids):
    text = UUID.sub(lambda m: ids.setdefault(m[0].lower(), f"id-{len(ids) + 1}"), text)
    return home_pattern().sub("~", text)


def calls(paths):
    ids, lines = {}, []
    for number, path in enumerate(paths, 1):
        response = json.loads(pathlib.Path(path).read_text(encoding="utf-8"))
        steps = response.get("trajectory", response)["steps"]
        total = int(response.get("numTotalSteps") or len(steps))
        if total != len(steps):
            raise ValueError(f"{pathlib.Path(path).name}: holds {len(steps)} of {total} steps; save the whole response")
        ran = {((step.get("metadata") or {}).get("toolCall") or {}).get("id") for step in steps}
        lines.append(f"conversation {number}: {len(steps)} steps")
        for index, step in enumerate(steps):
            row = [str(index), step["type"].removeprefix("CORTEX_STEP_TYPE_"),
                   step.get("status", "no saved status").removeprefix("CORTEX_STEP_STATUS_")]
            call = (step.get("metadata") or {}).get("toolCall")
            if call:
                row += [call["name"], call.get("argumentsJson", "")]
            else:
                shown = shown_input(step)
                if shown:
                    row += ["no saved call", json.dumps(shown, ensure_ascii=False)]
                for asked in (step.get("plannerResponse") or {}).get("toolCalls", []):
                    if not asked.get("id") or asked["id"] not in ran:
                        row += ["asked for", asked["name"], asked.get("argumentsJson", "")]
            inner = (step.get("mcpTool") or {}).get("toolCall")
            if inner:
                row += [step["mcpTool"].get("serverName", ""), inner.get("name", ""), inner.get("argumentsJson", "")]
            if "userInput" in step:
                row.append(json.dumps(step["userInput"].get("userResponse", ""), ensure_ascii=False))
            lines.append("  " + clean(" | ".join(row), ids).replace("\n", " "))
    return "\n".join(lines) + "\n"


def manifest(directory):
    directory = pathlib.Path(directory)
    files = []
    for path in sorted(directory.iterdir()):
        if path.name == "manifest.json":
            continue
        if path.is_symlink() or not path.is_file() or not NAME.fullmatch(path.name):
            raise ValueError(f"{path.name}: wu takes only plain .json, .md, .txt or .csv files here")
        data = path.read_bytes()
        text = path.name + "\n" + data.decode("utf-8")
        if CONTROL.search(text):
            raise ValueError(f"{path.name}: holds control characters, such as terminal colors")
        if home_pattern().search(text):
            raise ValueError(f"{path.name}: names this home folder")
        if UUID.search(text):
            raise ValueError(f"{path.name}: holds a conversation ID")
        files.append({"name": path.name, "bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()})
    if len({file["name"].lower() for file in files}) != len(files):
        raise ValueError("two files whose names differ only in capital letters")
    if not files:
        raise ValueError("no evidence files")
    listing = json.dumps({"format": FORMAT, "files": files}, indent=1) + "\n"
    if len(files) > MAX_FILES:
        raise ValueError(f"{len(files)} files; wu accepts {MAX_FILES}, so combine some")
    if sum(file["bytes"] for file in files) + len(listing) > MAX_BYTES:
        raise ValueError(f"more than {MAX_BYTES} bytes in all, which wu refuses")
    target = directory / "manifest.json"
    if target.exists() and json.loads(target.read_text(encoding="utf-8")).get("format") != FORMAT:
        raise ValueError("manifest.json: not written by this command, such as a sweep's; rename it")
    target.write_text(listing, encoding="utf-8")
    return len(files)


def main(argv):
    if len(argv) >= 2 and argv[0] == "calls":
        try:
            sys.stdout.write(calls(argv[1:]))
        except (OSError, ValueError) as error:
            print(f"refused: {error}", file=sys.stderr)
            return 1
        return 0
    if argv == ["clean"]:
        sys.stdout.write(clean(sys.stdin.read(), {}))
        return 0
    if len(argv) == 2 and argv[0] == "manifest":
        try:
            print(f"{manifest(argv[1])} files listed in manifest.json")
        except (OSError, ValueError) as error:
            print(f"refused: {error}", file=sys.stderr)
            return 1
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
