//go:build !windows

package vcache

import "os"

func pathStat(_ string, info os.FileInfo) (File, bool) { return verificationStat(info) }
