# Run the same bounded Windows gate locally and on GitHub Actions.
#Requires -Version 7.0
$ErrorActionPreference = 'Stop'
if (!$IsWindows) { throw 'Run on Windows with PowerShell 7' }

function Invoke-GoTests([string[]]$Packages, [string[]]$Required, [string]$Filter) {
    $flags = @('-json', '-count=1', '-timeout=10m')
    if ($Filter) { $flags += @('-run', $Filter) }
    $passed = @{}
    $count = 0
    $skipped = 0
    go test @flags @Packages | ForEach-Object {
        $event = ConvertFrom-Json -InputObject $_
        if ($event.Output) { Write-Host -NoNewline $event.Output }
        if ($event.Test -and $event.Test -notlike '*/*') {
            if ($event.Action -eq 'pass') { $passed[$event.Test] = $true; $count++ }
            if ($event.Action -eq 'skip') { $skipped++ }
        }
    }
    if ($LASTEXITCODE) { throw "go test failed ($LASTEXITCODE): $Packages" }
    Write-Host "Top-level tests: $count passed, $skipped skipped"
    # Go returns success for an empty -run or a skipped test. Neither proves coverage.
    foreach ($test in $Required) {
        if (!$passed.ContainsKey($test)) { throw "Required Windows test did not pass: $test" }
    }
}

Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    Invoke-GoTests -Packages @(
        './internal/privatefs', './internal/cache', './internal/discovery',
        './internal/vcache', './internal/mcp', './internal/render'
    ) -Required @(
        'TestFingerprintWithInProcessReuseOnly',
        'TestPrivateCreation', 'TestPrivateRepair', 'TestWindowsSensitivePaths',
        'TestChangeTimeUsesUnixNanoseconds', 'TestReplaceVerifiedArchiveAfterLiveCheck',
        'TestReplaceVerifiedSnapshotDoesNotClobberConcurrentManualWrite'
    )

    $required = @(
        'TestHistoryOfflineDrivePaths',
        'TestOfflineTerminalExitCode', 'TestOfflineTerminalCommandAndCwd',
        'TestOfflineDriveFiles', 'TestOfflineDriveFailedFiles', 'TestOfflineDriveMCP', 'TestOfflineDriveCanceled',
        'TestCLIHealthyRootCannotHideUnknownSQLiteCoverage', 'TestExportOfflineStandalone',
        'TestBriefSample', 'TestAuditSweepFreshRawCorpus', 'TestAuditSweepSaveFull',
        'TestAuditSweepSaveFullRejectsEmptyOrOversizedFull',
        'TestAuditSweepSaveFullNeverKeepsAMismatchedPair',
        'TestMovedArchiveLogFollowsDatabase', 'TestCheckMovedArchiveCleanAndWAL',
        'TestMCPSessionStdioRedactionAndImmutability', 'TestBackupConversationIncludesCommittedWAL',
        'TestRunLoopWaitsForOtherProcessAndTakesOverAfterCrash', 'TestWatchTickDaemonDown',
        'TestRunLoopSyncsIDEStoreReachedThroughCLISymlink', 'TestPollThatSyncsKeepsWatchRunning',
        'TestDeferredCheckKeepsStaleCopyWait'
    )
    $filter = '^(' + ($required -join '|') + ')$|^Test(FetchByID|History)'
    Invoke-GoTests -Packages @(
        '.', './internal/cli', './internal/completeness', './internal/validation', './internal/watcher'
    ) -Filter $filter -Required ($required + 'TestHistorySample' + 'TestFetchByIDRejectsWrongConversationFromSymlinkedWAL')
} finally {
    Pop-Location
}
