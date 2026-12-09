package pkgdb

import (
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
)

// Canonical spells name as the database index does: its directory with every symbolic link resolved within
// root, its final name as written. A merged-usr host thus finds /bin/sh under /usr/bin/sh.
func Canonical(root *fsroot.Root, name string) string {
	name = fsroot.Clean(name)
	if name == "/" {
		return name
	}

	// name is clean: its directory is what comes before its last slash, and the resolved directory, which RealDir
	// gives clean, takes its final name without path.Join, which would clean the whole path again.
	slash := strings.LastIndexByte(name, '/')

	dir := root.RealDir(name[:max(slash, 1)])
	if dir == "/" {
		return name[slash:]
	}

	return dir + name[slash:]
}

// LinkTarget is the canonical path a symbolic link at canonical link path points to, resolved like Canonical.
func LinkTarget(root *fsroot.Root, link, target string) string {
	if !strings.HasPrefix(target, "/") {
		target = path.Join(path.Dir(link), target)
	}

	return Canonical(root, target)
}
