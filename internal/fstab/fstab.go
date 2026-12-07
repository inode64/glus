// Package fstab tells whether a directory that a command reads lies on an entry of fstab that the system mounts on
// demand and that is not mounted now.
package fstab

import (
	"errors"
	"os"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
)

// MountInfo is the mount table of the running process.
const MountInfo = "/proc/self/mountinfo"

// ErrNotMounted reports a directory whose file system is not mounted: what lies below its mount point is an empty
// directory or an old copy, not what the system mounts there.
var ErrNotMounted = errors.New("is not mounted; mount it first: glus update mounts it while it runs")

// Check fails with ErrNotMounted, naming the mount point, when one of dirs lies on an entry of the fstab of root with
// the option noauto that is not mounted, as a /usr/portage shared over NFS that glus update mounts only while it
// runs. It passes when the mount table cannot be read: it cannot tell.
//
// Only the entries with noauto count: the system mounts the others when it boots, and for a system mounted
// elsewhere, as with --root, they are mounted where that system runs, not here.
func Check(root *fsroot.Root, mountInfo string, dirs ...string) error {
	points := lostfiles.OnDemand(root)
	if len(points) == 0 {
		return nil
	}

	mounted, known := mountedPoints(mountInfo)
	if !known {
		return nil
	}

	for _, point := range points {
		// mount follows a point written through a link, as /usr/portage to /var/db/repos/gentoo, and the mount table
		// tells where it leads; the directories may name either.
		resolved := root.RealDir(point)
		if mounted[root.Host(point)] || mounted[root.Host(resolved)] {
			continue
		}

		if holds(point, dirs) || holds(resolved, dirs) {
			return &notMountedError{point: point}
		}
	}

	return nil
}

// holds tells whether one of dirs is point or a directory below it.
func holds(point string, dirs []string) bool {
	for _, dir := range dirs {
		if dir != "" && fsroot.Within(fsroot.Clean(dir), point) {
			return true
		}
	}

	return false
}

// notMountedError names the mount point that ErrNotMounted reports.
type notMountedError struct {
	point string
}

func (e *notMountedError) Error() string {
	return e.point + " " + ErrNotMounted.Error()
}

func (*notMountedError) Unwrap() error {
	return ErrNotMounted
}

// mountedPoints are the mount points of the mount table, as the running system sees them, and whether it could be
// read.
func mountedPoints(mountInfo string) (map[string]bool, bool) {
	handle, err := os.Open(mountInfo) //nolint:gosec // The mount table of the process, or one that a test gives.
	if err != nil {
		return nil, false
	}

	mounts, err := lostfiles.ParseMountInfo(handle)
	closeErr := handle.Close()

	if err != nil || closeErr != nil {
		return nil, false
	}

	points := make(map[string]bool, len(mounts))
	for _, mount := range mounts {
		points[mount.Point] = true
	}

	return points, true
}
