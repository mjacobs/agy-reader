# Features in detail

- **[Search saved conversations](offline-export.md#search-saved-conversations)**
  with `agy-reader search`. Each matching step has an excerpt and a command
  to open it in context, even when only a saved JSON copy remains.
- **CLI connection discovery**: on Linux, matches the active `agy` process's
  HTTP listener to its explicit launch token or credentials exported to tools.
  Older daemons fall back to `cli.log`.
- **Rich transcript formatting**: renders `CodeAction` steps as `git`-style
  diffs and converts file URI paths into clickable local links so you can jump
  into your IDE. An `ASK_QUESTION` step shows each question, its options with
  the selected ones marked, and the answer given (the chosen option's text, the
  written-in response, or that it was skipped). A `SEARCH_WEB` step shows the
  query, the summary and the numbered sources of a web search, or the query and
  the error of a failed one; `FIND`, `READ_URL_CONTENT`, `LIST_RESOURCES` and
  `RPC_ACTION` steps show their stored payloads too; see
  [Offline export](offline-export.md).
  User requests, planner responses and captured checkpoint requests list their
  attachments with metadata and stored links; embedded media bytes are
  summarized rather than printed.
  A turn that ended early (canceled, stopped by a hook, failed, or cut off by
  a limit) gets a closing note, so a transcript that stops after a prompt does
  not read as complete.
  A step that went through an approval shows it. When a step has them, the
  transcript prints its pre-tool hook results, permissions, completed
  interactions (the request's reason, resource and answer), a pending
  interaction and background task details as JSON under their own headings.
  These can hold hook reasons and the approved command, so read a transcript
  before sharing it.
- **JSON sidecars for downstream tools**: daemon-backed fetches and syncs write
  `<uuid>.trajectory.json` next to the source session. Offline exports write only
  to stdout or the requested output file.
- **Antigravity 2.0 (IDE) coverage**: reads the IDE's conversations
  (`~/.gemini/antigravity`) through the same daemon RPCs, with automatic port
  and CSRF-token discovery from the IDE's logs.
- **Multi-root by default**: with no `--root`, every default store that exists
  (CLI, IDE, and T3 Code's Antigravity ACP roots) is covered in one
  invocation — one `--list`, one `--watch` process, one `doctor` for every
  surface. A surface whose daemon is down (e.g. the IDE is
  closed) just waits; it never fails the others.
