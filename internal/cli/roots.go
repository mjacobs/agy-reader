package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

// RootsFlag collects repeated --root values in the order they appear.
type RootsFlag []string

func (f *RootsFlag) String() string { return strings.Join(*f, ",") }

func (f *RootsFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

// FindSessionRoot locates the root that holds session id on disk, searching
// roots in order (the first root wins when several hold the id). found=false
// means no root has the id on disk; fetchByID then probes each root's daemon
// instead.
func FindSessionRoot(roots []string, id string) (root string, s discovery.Session, found bool, err error) {
	return FindSessionRootPolicy(roots, id, false, nil)
}

// FindSessionRootPolicy is FindSessionRoot with optional skipUnreadable
// handling for default-root scans: when skipUnreadable is true, unreadable
// stores emit a warning to warn and are skipped rather than aborting the scan.
func FindSessionRootPolicy(roots []string, id string, skipUnreadable bool, warn io.Writer) (root string, s discovery.Session, found bool, err error) {
	root, s, found, _, err = findSessionRootPolicy(roots, id, skipUnreadable, warn)
	return root, s, found, err
}

// findSessionRootPolicy returns, with skipUnreadable, the stores it skipped and
// why. A store is skipped when it cannot be listed or when an entry in it that
// cannot be read may be the source of id (discovery.FindByID); an unreadable
// entry that cannot be id's source does not skip anything. A skip for such an
// entry is a discovery.UnreadableSourceError: when no store then holds id
// readably, the caller must not ask a daemon for it (see FetchByIDPolicy).
func findSessionRootPolicy(roots []string, id string, skipUnreadable bool, warn io.Writer) (root string, s discovery.Session, found bool, skipped map[string]error, err error) {
	for _, r := range roots {
		s, found, err = discovery.FindByID(r, id)
		if err != nil {
			if skipUnreadable {
				if warn != nil {
					fmt.Fprintf(warn, "warning: skipping unreadable store %s: %v\n", r, err)
				}
				if skipped == nil {
					skipped = map[string]error{}
				}
				skipped[r] = err
				continue
			}
			return "", discovery.Session{}, false, nil, err
		}
		if found {
			return r, s, true, skipped, nil
		}
	}
	return "", discovery.Session{}, false, skipped, nil
}

// ResolveRoots turns explicit --root values into the ordered list of session
// roots this run operates on. Explicit roots win outright and suppress
// discovery; duplicates collapse so a repeated --root is not listed or synced
// twice. A ".." in a root is applied to the folder the name before it opens, as
// the operating system does (see storepath). With no explicit roots, resolution falls back to ANTIGRAVITY_CLI_ROOT
// or default-store discovery (see discovery.DefaultRoots).
func ResolveRoots(explicit []string) ([]string, error) {
	roots, _, err := ResolveRootsWithProblems(explicit)
	return roots, err
}

// ResolveRootsWithProblems is ResolveRoots plus the default store locations
// that could not be searched for stores (see
// discovery.DefaultStoreRootsAndProblems), read in the same pass as the roots.
// Explicit roots, from --root or ANTIGRAVITY_CLI_ROOT, have none: discovery
// does not run.
func ResolveRootsWithProblems(explicit []string) (roots, problems []string, err error) {
	if len(explicit) == 0 {
		if v := os.Getenv("ANTIGRAVITY_CLI_ROOT"); v != "" {
			return []string{storepath.Resolve(v)}, nil, nil
		}
		return discovery.DefaultStoreRootsAndProblems()
	}
	roots, err = resolveExplicitRoots(explicit)
	return roots, nil, err
}

// watchRoots is ResolveRoots for watch, which needs the path of a root that the
// operating system cannot open as it was given, to notice when it opens
// (agy-reader#2es1). found, the default roots, is the result when neither --root nor
// ANTIGRAVITY_CLI_ROOT is set: the stores under a HOME that cannot be opened are
// looked for only once.
func watchRoots(explicit, found []string) []string {
	if len(explicit) == 0 {
		v := os.Getenv("ANTIGRAVITY_CLI_ROOT")
		if v == "" {
			return found
		}
		explicit = []string{v}
	}
	seen := map[string]bool{}
	roots := []string{}
	for _, path := range explicit {
		root := filepath.Clean(storepath.Resolve(path))
		if seen[root] {
			continue
		}
		seen[root] = true
		if storepath.Blocked(path, root) {
			root = path
		}
		roots = append(roots, root)
	}
	return roots
}

func resolveExplicitRoots(explicit []string) ([]string, error) {
	if len(explicit) > 0 {
		seen := map[string]bool{}
		roots := []string{}
		for _, r := range explicit {
			r = filepath.Clean(storepath.Resolve(r))
			if seen[r] {
				continue
			}
			seen[r] = true
			roots = append(roots, r)
		}
		return roots, nil
	}
	return discovery.DefaultRoots()
}

// warnDefaultRootProblems prints one warning per default store location that
// could not be searched, so stores hidden behind it are not missed silently.
func warnDefaultRootProblems(w io.Writer, problems []string) {
	for _, p := range problems {
		fmt.Fprintf(w, "warning: cannot search for stores in %s\n", p)
	}
}
