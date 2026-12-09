package updatecmd

import (
	"context"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/internal/stale"
	"github.com/inode64/glus/portage/vdb"
)

// rebuildModules builds again from source the packages that build kernel modules and hold none for the newest
// kernel, the one that boots next: a binary package holds those of the kernel of the host that built it.
// Portage's @module-rebuild would build them all on every run, and none with --update. linux-mod-r1 builds them
// for the kernel that /usr/src/linux selects: when it selects other sources, building them would not give the
// newest kernel its modules, and the step warns instead.
func (j *job) rebuildModules() int {
	// Reading the packages takes moments: the run stops between its commands, not within them.
	ctx := context.Background()

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		j.run.error("Cannot read the installed packages: " + err.Error())

		return refused
	}

	if distro.Container(root) {
		return j.skip("A container runs the kernel of its host")
	}

	database, err := vdb.Open(root)
	if err != nil {
		j.run.error("Cannot read the installed packages: " + err.Error())

		return refused
	}

	list, err := kernels.ExternalModules(ctx, database)
	if err != nil {
		j.run.error("Cannot read the installed packages: " + err.Error())

		return refused
	}

	newest := stale.ReadKernel(j.sys.root).Newest
	lacking := kernels.Lacking(list, newest)

	switch {
	case len(list) == 0:
		return j.skip("No package builds kernel modules")
	case newest == "":
		return j.skip("The newest kernel cannot be told")
	case len(lacking) == 0:
		return j.skip("Every package holds the kernel modules of " + newest)
	}

	lack := "Packages lack the kernel modules of " + newest

	switch {
	case j.binaryOnly():
		j.run.warn(lack + ", and the binary-only policy prevents building them from source")

		return 0
	case !j.selectsSources(root, newest):
		j.run.warn(lack + ", and /usr/src/linux selects other sources: eselect kernel set those of " + newest +
			", then glus update --modules")

		return 0
	}

	targets := make([]string, 0, len(lacking))
	for _, item := range lacking {
		targets = append(targets, "="+item.Package)
	}

	return j.buildFromSource(targets)
}

// selectsSources tells whether /usr/src/linux selects the sources that the kernel release was built from.
func (j *job) selectsSources(root *fsroot.Root, release string) bool {
	found, err := kernels.Find(root)
	if err != nil {
		j.run.warn("Cannot read the kernels: " + err.Error())

		return false
	}

	for _, item := range found {
		if item.Release == release {
			return item.Selected
		}
	}

	return false
}
