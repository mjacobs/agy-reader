# Run the full Go suite locally and on GitHub Actions.
#Requires -Version 7.3
$ErrorActionPreference = 'Stop'
if (!$IsWindows) { throw 'Run on Windows with PowerShell 7.3 or later' }

function Invoke-GoTests([string[]]$Required) {
    $flags = @('-json', '-count=1', '-timeout=30m')
    $passed = @{}
    $count = 0
    $skipped = 0
    go test @flags ./... | ForEach-Object {
        $event = ConvertFrom-Json -InputObject $_
        if ($event.Output) { Write-Host -NoNewline $event.Output }
        if ($event.Test -and $event.Test -notlike '*/*') {
            if ($event.Action -eq 'pass') { $passed[$event.Test] = $true; $count++ }
            if ($event.Action -eq 'skip') { $skipped++ }
        }
    }
    if ($LASTEXITCODE) { throw "go test failed ($LASTEXITCODE)" }
    Write-Host "Top-level tests: $count passed, $skipped skipped"
    # Go can return success even when a required test is missing or skipped.
    foreach ($test in $Required) {
        if (!$passed.ContainsKey($test)) { throw "Required Windows test did not pass: $test" }
    }
}

Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    Invoke-GoTests -Required @(
        'TestFingerprintWithInProcessReuseOnly',
        'TestPrivateCreation', 'TestPrivateRepair', 'TestWindowsSensitivePaths',
        'TestChangeTimeUsesUnixNanoseconds', 'TestReplaceVerifiedArchiveAfterLiveCheck',
        'TestReplaceVerifiedSnapshotDoesNotClobberConcurrentManualWrite',
        'TestHistoryOfflineDrivePaths',
        'TestOfflineTerminalExitCode', 'TestOfflineTerminalCommandAndCwd',
        'TestOfflineDriveFiles', 'TestOfflineDriveFailedFiles', 'TestOfflineDriveMCP', 'TestOfflineDriveCanceled',
        'TestCLIHealthyRootCannotHideUnknownSQLiteCoverage', 'TestExportOfflineStandalone',
        'TestBriefSample', 'TestBriefQuotesStore', 'TestAuditSweepFreshRawCorpus', 'TestAuditSweepSaveFull',
        'TestAuditSweepSaveFullRejectsEmptyOrOversizedFull',
        'TestAuditSweepSaveFullNeverKeepsAMismatchedPair',
        'TestMovedArchiveLogFollowsDatabase', 'TestCheckMovedArchiveCleanAndWAL',
        'TestMCPSessionStdioRedactionAndImmutability', 'TestBackupConversationIncludesCommittedWAL',
        'TestRunLoopWaitsForOtherProcessAndTakesOverAfterCrash', 'TestWatchTickDaemonDown',
        'TestClosedPortAndOtherServiceBothMeanDaemonGone',
        'TestRunLoopSyncsIDEStoreReachedThroughCLISymlink', 'TestPollThatSyncsKeepsWatchRunning',
        'TestDeferredCheckKeepsStaleCopyWait',
        'TestHistorySample', 'TestFetchByIDRejectsWrongConversationFromSymlinkedWAL',
        'TestShellWord', 'TestMaskedShowRoot', 'TestCheckCommandInShell', 'TestWatchMovedWALImage',
        'TestWatchDropsFetchWhenItsLinkLeadsElsewhere',
        'TestWatchReleasesStoreItsOtherNameLeft',
        'TestWatchWaitsForOwnerOfStoreItsLinkNowLeadsTo',
        'TestBriefControlCharactersInNames',
        'TestCLIDoctorHealthAndVersionSkew',
        'TestCollectSidecarsTreatsDirectoryMetacharactersLiterally',
        'TestDoctorReportsProvidersDirThatCannotBeSearched',
        'TestListWarnsWhenProvidersDirCannotBeSearched',
        'TestResolveRootsDedupesExplicitDuplicates',
        'TestResolveRootsExplicitWinInOrder',
        'TestRunFetchRefusesWhenTheUnreadableDatabaseMayBeTheSourceBesideReadablePB',
        'TestRunUsageFailsWhenProvidersDirHidesOnlyStore',
        'TestRunUsageReadsTheFolderTheRootOpens',
        'TestSearchAcrossStores',
        'TestSearchCommandEvidence',
        'TestSearchLiteralIDs',
        'TestSearchMasksStoreNamesAndReportsListingFailures',
        'TestSearchOfflineReadOnlyAndMasked',
        'TestSearchSampleAndOpenEachStep',
        'TestSearchTerminalSafePaths',
        'TestShowIsOfflineReadOnlyAndMasked',
        'TestShowCountsAConversationItCannotOpen', 'TestShowOpensAReadableFileBesideAClosedOne',
        'TestShowNeverWritesToAStore',
        'TestEvidenceCacheBoundedLRUEviction',
        'TestEvidenceCacheEvictsAfterSelfStamp',
        'TestEvidenceCacheNeverCachesCorruptAndEvictsOnCorruption',
        'TestEvidenceCacheReusesSettledFilesAndSupportsRoot',
        'TestEvidenceCacheSkipsRecentMtimeAndCtimeAndClockRegression',
        'TestRepairExistingCycleAndUnsupportedStamp',
        'TestScanRootsFailsOnlyWhenNothingWasRead',
        'TestScanRootsFailsWhenNoSidecarOpens',
        'TestScanRootsFailsWhenNoStoreIsReadable',
        'TestScanRootsSkipsUnreadableStoreWhenAsked',
        'TestRefusalMemoPrunesMissingSources',
        'TestRunLoopDefaultRootsSkipsCircularSymlinkT3Store',
        'TestRunLoopRetargetedAliasDeleteEdgeCases',
        'TestWatchCaptureRefusalRefusesSwappedConversationsLink'
    )
} finally {
    Pop-Location
}
