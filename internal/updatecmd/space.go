package updatecmd

import (
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const gib = 1 << 30

// buildDir is a directory where the builds write, as a variable of Portage names it.
type buildDir struct {
	name, fallback, below string
	// packages is set for PKGDIR, which only the builds that make binary packages write to.
	packages bool
}

// buildDirs are the builds in PORTAGE_TMPDIR/portage, the sources in DISTDIR, and the binary packages in PKGDIR.
func buildDirs() []buildDir {
	return []buildDir{
		{name: "PORTAGE_TMPDIR", fallback: "/var/tmp", below: "portage", packages: false},
		{name: "DISTDIR", fallback: "/var/cache/distfiles", below: "", packages: false},
		{name: "PKGDIR", fallback: "/var/cache/binpkgs", below: "", packages: true},
	}
}

// addSpaceCheck checks the free space before the builds, unless min_free_gb is 0 or the run builds nothing.
func (j *job) addSpaceCheck() {
	if j.set.minFreeGB > 0 && j.set.pretend != yes && j.set.fetch != yes {
		j.add("Check free space", j.checkSpace)
	}
}

// checkSpace stops the run before the builds when a filesystem that they write to has less free space than
// min_free_gb: a build that fills it fails midway, maybe after hours, and leaves the rest of the run undone.
func (j *job) checkSpace() int {
	features, _ := j.portageVar("FEATURES", io.Discard)
	packages := slices.ContainsFunc(strings.Fields(features), func(feature string) bool {
		return feature == "buildpkg" || feature == "buildsyspkg"
	})

	var free, low []string

	for _, dir := range buildDirs() {
		if dir.packages && !packages {
			continue
		}

		value, status := j.portageVar(dir.name, io.Discard)
		if status != 0 || value == "" {
			value = filepath.Join(j.sys.root, dir.fallback)
		}

		path := existing(filepath.Join(value, dir.below))

		bytes, err := j.sys.freeSpace(path)
		if err != nil {
			j.run.warn("Unable to read the free space of " + path + ": " + err.Error())

			continue
		}

		word := path + " (" + dir.name + "): " + strconv.FormatFloat(bytes/gib, 'f', 1, 64) + " GiB"
		free = append(free, word)

		if bytes < float64(j.set.minFreeGB)*gib {
			low = append(low, word)
		}
	}

	if len(low) > 0 {
		j.run.error("Not enough free space for the builds, which min_free_gb wants " + strconv.Itoa(j.set.minFreeGB) +
			" GiB free: " + strings.Join(low, ", "))

		return refused
	}

	if len(free) > 0 {
		j.run.info("Free space: " + strings.Join(free, ", "))
	}

	return 0
}

// existing is path, or its nearest parent that exists, as Portage creates the directories that it writes to.
func existing(path string) string {
	for !isDir(path) {
		parent := filepath.Dir(path)
		if parent == path {
			break
		}

		path = parent
	}

	return path
}

// freeSpace is the space, in bytes, that the filesystem of path has free for those that are not root, who fail
// when it runs out, as Portage builds as the user portage.
func freeSpace(path string) (float64, error) {
	var stat syscall.Statfs_t

	err := syscall.Statfs(path, &stat)
	if err != nil {
		return 0, err //nolint:wrapcheck // The caller names the path.
	}

	return float64(stat.Bavail) * float64(stat.Bsize), nil
}
