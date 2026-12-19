// Package storepath reads a path to a session store the way the operating
// system opens it.
//
// The path functions of path/filepath work on text: Clean, Join and Abs cancel
// "name/.." by its spelling, and Abs starts a relative path at $PWD, which may
// spell the working directory through a symbolic link. The operating system
// starts at the physical working directory and follows a link before it applies
// the ".." after it, so the two can name different folders. Every path to a
// store goes through this package before path/filepath cleans or joins it, so
// that one spelling always means one store (agy-reader#8623).
package storepath

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// maxLinks bounds the links Resolve follows, which also ends a cycle of links.
// Linux allows 40 in one path lookup.
const maxLinks = 40

// unopenable stands in a resolved path for a ".." that the operating system
// cannot apply. No folder has this name, so the path opens nothing however it is
// cleaned or joined, and a lookup stops at the same element, with the same error,
// as a lookup of the path as given.
const unopenable = ".. (cannot be opened)"

// The operating system also limits a whole lookup: the links it follows and the
// length of the path. Each name in such a path can open on its own, so these
// stand for the last ".." of one, and LimitError tells the failure from a missing
// folder.
const (
	tooManyLinks = ".. (cannot be opened: too many symbolic links)"
	tooLong      = ".. (cannot be opened: path too long)"
)

// Resolve returns a spelling of path that is safe to clean and join as text: a
// ".." stays only at the start of a relative path. The result opens the folder
// that the operating system opens at path, or nothing when it opens nothing
// there. A path with no ".." element is returned unchanged, and so is every path
// on Windows, which applies ".." to the spelling itself.
//
// Names are kept where they can be, because a store can be recognized by the name
// it is reached by. Earlier links keep their names when ".." stays inside them.
// When ".." leaves a link to go elsewhere, that "link/.." is resolved on disk;
// a link keeps its name after ".." only when the next element returns immediately
// through that same link name to the same folder, rather than text-cleaning across
// a neighboring link (agy-reader#0690).
func Resolve(path string) string {
	if runtime.GOOS == "windows" || !hasParent(path) {
		return path
	}
	dir := follow(path)
	// follow looks up one prefix at a time, in fewer links than the path needs.
	// The result must not open what the path as given is over a limit for.
	if limit := limitOf(path); limit != "" && limitOf(dir) != limit {
		return stopAtLastParent(path, limit)
	}
	return dir
}

// follow applies each ".." of path to the folder before it.
func follow(path string) string {
	r := resolver{}
	dir := ""
	if filepath.IsAbs(path) {
		dir = string(filepath.Separator)
	}
	if dir = r.walk(dir, path); dir == "" {
		return "."
	}
	return dir
}

// limitOf returns the element that stands for the limit a lookup of path
// exceeds, or "" when it exceeds none.
func limitOf(path string) string {
	_, err := os.Stat(path)
	switch {
	case errors.Is(err, syscall.ELOOP):
		return tooManyLinks
	case errors.Is(err, syscall.ENAMETOOLONG):
		return tooLong
	}
	return ""
}

// stopAtLastParent returns path with its last ".." replaced by limit.
func stopAtLastParent(path, limit string) string {
	names := elements(path)
	last := len(names) - 1
	for names[last] != ".." {
		last--
	}
	separator := string(filepath.Separator)
	before := strings.Join(names[:last], separator)
	if filepath.IsAbs(path) {
		before = separator + before
	}
	return filepath.Join(follow(before), limit, strings.Join(names[last+1:], separator))
}

// Unopenable reports whether path is the result of resolving a path that the
// operating system could not open.
func Unopenable(path string) bool {
	return slices.ContainsFunc(elements(path), func(name string) bool {
		return name == unopenable || name == tooManyLinks || name == tooLong
	})
}

// Blocked reports whether the operating system cannot open path, which has a "..",
// for one of the reasons that Resolve marks: it cannot apply a "..", or the path is
// over a limit. resolved is the result of Resolve(path). It can have no mark for a
// limit, because names after the last ".." that are over it on their own are kept
// (agy-reader#698w).
func Blocked(path, resolved string) bool {
	return Unopenable(resolved) || hasParent(path) && limitOf(path) != ""
}

// LimitError returns the error of looking up the path that resolved to path, if
// the operating system refuses it for its number of links or its length. The
// resolved path itself only looks missing. It is nil for any other path.
func LimitError(path string) error {
	for _, name := range elements(path) {
		switch name {
		case tooManyLinks:
			return &os.PathError{Op: "stat", Path: path, Err: syscall.ELOOP}
		case tooLong:
			return &os.PathError{Op: "stat", Path: path, Err: syscall.ENAMETOOLONG}
		}
	}
	return nil
}

// Abs returns the absolute, cleaned form of Resolve(path). A relative path
// starts at the physical working directory, whatever $PWD calls it.
func Abs(path string) (string, error) {
	path = Resolve(path)
	if runtime.GOOS == "windows" || filepath.IsAbs(path) {
		return filepath.Abs(path)
	}
	wd, err := syscall.Getwd()
	if err == nil {
		// wd has no links, so a leading ".." cancels its last name correctly.
		return filepath.Join(wd, path), nil
	}
	// The system call cannot return a path over its length limit. os.Getwd can.
	if wd, err = os.Getwd(); err != nil {
		return "", err
	}
	if _, err := os.Stat(wd); err != nil {
		// Too long to look up, so os.Getwd did not take it from $PWD but built
		// it from the names of the folders. It has no links either, and the
		// leading ".." can shorten it to a path that opens.
		return filepath.Join(wd, path), nil
	}
	// $PWD can spell the folder through links, so ".." is resolved against it.
	return follow(wd + string(filepath.Separator) + path), nil
}

func hasParent(path string) bool {
	for _, name := range elements(path) {
		if name == ".." {
			return true
		}
	}
	return false
}

func elements(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == filepath.Separator })
}

// StatParent looks up the folder that a ".." leads to. Only tests replace it, for a
// lookup that fails once: no real one can be made to (agy-reader#k8vq).
var StatParent = os.Stat

type resolver struct {
	links int
	// stopped is set once the operating system cannot apply a "..".
	stopped bool
}

// walk applies the elements of path to dir. dir is "" for the working
// directory, and has ".." elements only at its start.
func (r *resolver) walk(dir, path string) string {
	leftLink := ""
	for _, name := range elements(path) {
		switch {
		case name == ".":
		case name == ".." && r.stopped:
			dir = filepath.Join(dir, unopenable)
			leftLink = ""
		case name == "..":
			prev := dir
			var followed bool
			dir, followed = r.parent(dir)
			if followed && !r.stopped {
				leftLink = prev
			} else {
				leftLink = ""
			}
		default:
			next := filepath.Join(dir, name)
			if leftLink != "" && name == filepath.Base(leftLink) && sameFolder(leftLink, next) {
				dir = leftLink
			} else {
				dir = next
			}
			leftLink = ""
		}
	}
	return dir
}

// parent returns the folder that the operating system opens at dir/.. and
// reports whether the lookup left a symbolic link to get there.
func (r *resolver) parent(dir string) (string, bool) {
	followed := false
	for !r.stopped {
		if dir == "" || filepath.Base(dir) == ".." {
			return filepath.Join(dir, ".."), followed
		}
		up := dir + string(filepath.Separator) + ".."
		if _, err := StatParent(up); err != nil {
			r.stopped = true
			break
		}
		holder := filepath.Dir(dir)
		if sameFolder(up, holder) {
			if holder == "." {
				return "", followed
			}
			return holder, followed
		}
		// Only a link has a parent other than the folder it is in.
		target, err := os.Readlink(dir)
		if err != nil || r.links == maxLinks {
			r.stopped = true
			break
		}
		followed = true
		r.links++
		switch {
		case filepath.IsAbs(target):
			holder = string(filepath.Separator)
		case holder == ".":
			holder = ""
		}
		dir = r.walk(holder, target)
	}
	return filepath.Join(dir, unopenable), followed
}

func sameFolder(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil || !ai.IsDir() {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}
