// Package fstab tells whether a directory that a command reads lies on an entry of fstab that the system mounts on
// demand and that is not mounted now.
package fstab

import (
	"errors"
	"slices"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/config"
)

// MountInfo is the mount table of the running process.
const MountInfo = lostfiles.DefaultMountInfo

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

		if holds(root, point, dirs) || holds(root, resolved, dirs) {
			return &notMountedError{point: point}
		}
	}

	return nil
}

// OpenPortage opens the system at dir for a command that reads the trees of Portage, its repositories and its
// profile, and fails with ErrNotMounted while one of them is not mounted: what lies there would be empty or stale.
func OpenPortage(dir string) (*fsroot.Root, error) {
	root, err := fsroot.New(dir)
	if err != nil {
		return nil, err
	}

	err = Check(root, MountInfo, config.Dirs(root)...)
	if err != nil {
		return nil, err
	}

	return root, nil
}

// LoadProfile loads the configuration of root for a command that needs what the profile sets, as CONFIG_PROTECT, and
// fails with ErrNotMounted while the profile is not mounted: it would read as invalid, or its repository as not
// configured. A repository that the profile does not need may be missing.
func LoadProfile(root *fsroot.Root) (*config.Config, error) {
	cfg, loadErr := config.Load(root)

	dirs := config.Dirs(root)
	if loadErr == nil {
		dirs = cfg.ProfileDirs()
	}

	err := Check(root, MountInfo, dirs...)
	if err != nil {
		return nil, err
	}

	return cfg, loadErr
}

// holds tells whether one of dirs is point or a directory below it, as written or through its links: a directory
// may lead to the point, as /var/db/repos/gentoo to /usr/portage.
func holds(root *fsroot.Root, point string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool {
		return dir != "" && (fsroot.Within(fsroot.Clean(dir), point) || fsroot.Within(root.RealDir(dir), point))
	})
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
	mounts, known := lostfiles.ReadMountTable(mountInfo)
	if !known {
		return nil, false
	}

	points := make(map[string]bool, len(mounts))
	for _, mount := range mounts {
		points[mount.Point] = true
	}

	return points, true
}
