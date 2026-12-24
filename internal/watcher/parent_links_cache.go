package watcher

import "github.com/mjacobs/agy-reader/internal/subagent"

// parentEvidenceCache reuses parsed parent-link evidence for settled, unchanged
// sidecars across watch ticks while staying strictly bounded in memory.
var parentEvidenceCache = subagent.NewEvidenceCache(subagent.DefaultEvidenceCacheMaxEntries)
