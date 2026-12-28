package cli

import (
	"fmt"
	"runtime"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

// showStep is the command that opens one step of a saved conversation. The
// root is already a shell word, since a masked store needs a variable instead.
// The -- keeps an id such as latest from being read as a shortcut.
func showStep(step int, root, id string) string {
	return fmt.Sprintf("agy-reader show --around %d --root %s -- %s", step, root, shellWord(id))
}

// A redacted path could name a different directory. Require an explicit
// value from the shell rather than printing the original or using the mask.
func shellRoot(path, display string) string {
	if path == display {
		return shellWord(display)
	}
	if runtime.GOOS == "windows" {
		return `$(if ($env:ANTIGRAVITY_CLI_ROOT) { $env:ANTIGRAVITY_CLI_ROOT } else { throw 'Set ANTIGRAVITY_CLI_ROOT to the masked store' })`
	}
	return `"${ANTIGRAVITY_CLI_ROOT:?set ANTIGRAVITY_CLI_ROOT to the masked store}"`
}

func shellWord(s string) string { return storepath.ShellWord(s) }
