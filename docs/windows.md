# Windows (experimental, amd64)

From this fork in PowerShell, with Go 1.25+ and Git on PATH:

```powershell
.\scripts\build-windows.ps1 -Plain
.\bin\agy-reader.exe --version
.\bin\agy-reader.exe --list
.\bin\agy-reader.exe export last --format=json --out=chat.json
```

Omit `-Plain` to embed the console manifest, icon and product metadata using `go-winres` on PATH. The output is two native console programs; no service, WSL, SQLite CLI or C compiler is required. Use a local NTFS folder. Existing export targets are refused. Exports are **not redacted**. Prefer `--out` over shell redirection so the program can apply a protected DACL at creation.

`--root` points to the store containing `conversations`, not the folder of individual databases. For example:

```powershell
$store = Join-Path $env:USERPROFILE '.gemini\antigravity-cli'
.\bin\agy-reader.exe export --root $store last --out=chat.md
```

Configure a local MCP client to launch `bin\agy-reader-mcp.exe` by absolute path over stdio. Optional arguments: `--root`, followed by the absolute store path. No network listener is needed. This reader uses the existing offline SQLite/protobuf implementation. Windows metadata is captured by handle; persistent verification reuse stays disabled without a reliable boot identifier.

## Scope and limits

- Windows tests use synthetic data, a mock daemon and an actual stdio child. They do not certify a real Antigravity version or live store. Linux/macOS process discovery is not ported. Log discovery and the existing explicit daemon settings remain available; never put credentials in command lines or logs.
- Keep `--watch` off production stores until live discovery, concurrent archive moves, handle sharing, daemon restart and permissions are independently validated. NTFS may deny renaming a file held open by SQLite. Replaying the saved WAL image tests recovery, not a live rename.
- Windows folder permissions, symlink privileges, UNC/network filesystems, redirected profiles, cross-account access and other architectures require separate qualification. A local Windows test run is not a full Unix regression pass. Some upstream fixtures assume Unix path, shell, link or mode semantics.

## Local checks

```powershell
go vet . ./cmd/... ./internal/...
go test -count=1 ./internal/privatefs ./internal/cache ./internal/discovery ./internal/vcache ./internal/mcp ./internal/render
go test -count=1 -run 'TestMCPSessionStdioRedactionAndImmutability|TestCheckMovedArchiveCleanAndWAL' ./internal/validation
go test -count=1 -run 'TestBackupConversationIncludesCommittedWAL|TestRunLoopWaitsForOtherProcessAndTakesOverAfterCrash|TestRunLoopSyncsIDEStoreReachedThroughCLISymlink|TestWatchTickDaemonDown' ./internal/watcher
```
