//go:build !linux && !darwin

package cache

import "os"

func fileIdentityFromInfo(os.FileInfo) (FileIdentity, bool)  { return FileIdentity{}, false }
func dirIdentityFromInfo(os.FileInfo) (uint64, uint64, bool) { return 0, 0, false }
