package updatecmd

import (
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/kernels"
)

const (
	gib = 1 << 30
	mib = 1 << 20
	// defaultDistdir and defaultPkgdir are the DISTDIR and the PKGDIR of Portage, unless its configuration sets others.
	defaultDistdir = "/var/cache/distfiles"
	defaultPkgdir  = "/var/cache/binpkgs"
)

// buildDir is a directory where the builds write, as a variable of Portage names it.
type buildDir struct {
	name, fallback, below string
	// packages is set for PKGDIR, which only the builds that make binary packages write to.
	packages bool
}

// buildDirs are the builds in PORTAGE_TMPDIR/portage, the sources in DISTDIR, and the binary packages in PKGDIR.
func buildDirs() []buildDir {
	return []buildDir{
		{name: tmpdirVar, fallback: "/var/tmp", below: "portage", packages: false},
		{name: distdirVar, fallback: defaultDistdir, below: "", packages: false},
		{name: pkgdirVar, fallback: defaultPkgdir, below: "", packages: true},
	}
}

// aptDirs are where an upgrade on Debian and Ubuntu writes: the archives that apt downloads, and the packages that
// dpkg unpacks below /.
func aptDirs() []buildDir {
	return []buildDir{
		{name: "archives", fallback: "/var/cache/apt/archives", below: "", packages: false},
		{name: "installed", fallback: "/", below: "", packages: false},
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
// On Debian and Ubuntu, it does before the upgrade, which also needs room in /boot for a new kernel.
func (j *job) checkSpace() int {
	what := "the builds"
	dirs, values, packages := buildDirs(), map[string]string{}, false

	if j.set.debian {
		what, dirs = "the upgrade", aptDirs()
	} else {
		values, packages = j.buildValues()
	}

	unmounted, err := j.pendingMounts()
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	free, low, problems := spaceOf(j.sys, dirs, values, packages, j.set.minFreeGB, unmounted)
	for _, problem := range problems {
		j.run.warn(problem)
	}

	status := 0

	if len(low) > 0 {
		j.run.error("Not enough free space for " + what + ", which min_free_gb wants " + strconv.Itoa(j.set.minFreeGB) +
			" GiB free: " + strings.Join(low, ", "))

		status = refused
	}

	if j.set.debian && !j.bootRoom() {
		status = refused
	}

	if status == 0 && len(free) > 0 {
		j.run.info("Free space: " + strings.Join(free, ", "))
	}

	return status
}

// A plan records mounts without making them. A share already held through Sermo is in place.
func (j *job) pendingMounts() ([]string, error) {
	if len(j.mounted) == 0 || !j.run.dryRun && !j.run.debug {
		return nil, nil
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return nil, err
	}

	return unmountedTrees(root, j.sys.mountInfo, j.mounted)
}

// buildValues are the directories that the builds write to, as the variables of Portage set them, and whether the
// builds make binary packages.
func (j *job) buildValues() (map[string]string, bool) {
	features, _ := j.portageVar(featuresVar, io.Discard)
	values := map[string]string{}

	for _, dir := range buildDirs() {
		if !dir.packages || buildsPackages(features) {
			value, status := j.portageVar(dir.name, io.Discard)
			if status == 0 {
				values[dir.name] = value
			}
		}
	}

	return values, buildsPackages(features)
}

// bootRoom tells whether /boot has room for a kernel as large as the largest one that it holds, as glus doctor
// tells: an upgrade of the kernel writes the new one before it removes any, and one that fills /boot fails midway,
// leaving dpkg with packages to configure. A container has no /boot of its own to check.
func (j *job) bootRoom() bool {
	root, err := fsroot.New(j.sys.root)
	if err != nil || distro.Container(root) {
		return true
	}

	found, err := kernels.Find(root)
	if err != nil {
		j.run.warn("Unable to read the kernels: " + err.Error())
	}

	largest, size := largestKernel(root, found)
	if size == 0 {
		return true
	}

	path := root.Host(kernels.BootDir)

	bytes, err := j.sys.freeSpace(path)
	if err != nil {
		j.run.warn("Unable to read the free space of " + path + ": " + err.Error())

		return true
	}

	if bytes >= float64(size) {
		return true
	}

	j.run.error("Not enough free space in " + path + " for a new kernel: " + mebibytes(bytes) + " free, and the " +
		"kernel " + largest.Release + " takes " + mebibytes(float64(size)))

	return false
}

// mebibytes words a size in bytes in MiB.
func mebibytes(bytes float64) string {
	return strconv.FormatFloat(bytes/mib, 'f', 0, 64) + " MiB"
}

// buildsPackages tells whether the builds make binary packages, with the FEATURES of Portage.
func buildsPackages(features string) bool {
	return slices.ContainsFunc(strings.Fields(features), func(feature string) bool {
		return feature == "buildpkg" || feature == "buildsyspkg"
	})
}

// spaceOf reads the free space of the filesystems of dirs, those that the builds write to, where values, the
// variables of Portage, put them, or their defaults within the root of sys, and PKGDIR only when the builds make
// packages.
// A directory below one of unmounted, which glus update mounts first, is not read: below it is another filesystem.
// It returns how much each one has, those below minimum GiB, and what could not be read.
func spaceOf(sys *system, dirs []buildDir, values map[string]string, packages bool, minimum int,
	unmounted []string,
) ([]string, []string, []string) {
	var free, low, problems []string

	for _, dir := range dirs {
		if dir.packages && !packages {
			continue
		}

		value := values[dir.name]
		if value == "" {
			value = filepath.Join(sys.root, dir.fallback)
		}

		if heldBy(unmounted, value) != "" {
			free = append(free, filepath.Join(value, dir.below)+" ("+dir.name+"): not mounted")

			continue
		}

		path := existing(filepath.Join(value, dir.below))

		bytes, err := sys.freeSpace(path)
		if err != nil {
			problems = append(problems, "Unable to read the free space of "+path+": "+err.Error())

			continue
		}

		word := path + " (" + dir.name + "): " + strconv.FormatFloat(bytes/gib, 'f', 1, 64) + " GiB"
		free = append(free, word)

		if bytes < float64(minimum)*gib {
			low = append(low, word)
		}
	}

	return free, low, problems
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
