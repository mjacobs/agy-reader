package cli

import (
	"fmt"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

// showStep is the command that opens one step of a saved conversation. The
// root is already a shell word, since a masked store needs a variable instead.
// The -- keeps an id such as latest from being read as a shortcut.
func showStep(step int, root, id string) string {
	return fmt.Sprintf("agy-reader show --around %d --root %s -- %s", step, root, shellWord(id))
}

func shellWord(s string) string { return storepath.ShellWord(s) }
