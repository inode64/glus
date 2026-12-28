package updatecmd

import (
	"context"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/update"
	"github.com/inode64/glus/portage/vdb"
)

// rebuildCategories builds again the installed packages of the categories of --rebuild: each slot, from the best
// version that emerge can install in it.
func (j *job) rebuildCategories() int {
	targets, status := j.rebuildTargets()
	if status != 0 || len(targets) == 0 {
		return status
	}

	return j.compile(append([]string{"--"}, targets...)...)
}

// rebuildTargets are the installed slots of the categories, as atoms for emerge, which takes no wildcard. emerge
// stops before it builds anything when an atom has no version to install, so a slot without one is left out,
// with a warning; --exclude leaves out the others.
func (j *job) rebuildTargets() ([]string, int) {
	// Reading the packages takes moments: the run stops between its commands, not within them.
	ctx := context.Background()

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return nil, j.unreadPackages(err)
	}

	checker, err := update.New(ctx, root)
	if err != nil {
		return nil, j.unreadPackages(err)
	}

	categories := fields(j.set.categories)

	slots, status := j.installedSlots(checker.Installed(), categories)
	if status != 0 {
		return nil, status
	}

	results, err := checker.Check(ctx, slots, false)
	if err != nil {
		j.run.error("Cannot tell what emerge can install: " + err.Error())

		return nil, refused
	}

	for _, problem := range checker.Problems {
		j.run.warn(problem)
	}

	targets, warnings := update.Installable(results)
	for _, warning := range warnings {
		j.run.warn(warning)
	}

	if len(targets) == 0 {
		return nil, j.skip("No package of " + strings.Join(categories, " ") + " can be installed")
	}

	return targets, 0
}

// unreadPackages tells that err kept the installed packages from being read, and refuses the step.
func (j *job) unreadPackages(err error) int {
	j.run.error("Cannot read the installed packages: " + err.Error())

	return refused
}

// installedSlots are the installed slots of the categories, as atoms; a category without installed packages is
// refused, as the mistyped name it likely is.
func (j *job) installedSlots(installed []vdb.Package, categories []string) ([]string, int) {
	found := map[string]bool{}

	var slots []string

	for _, pkg := range installed {
		if slices.Contains(categories, pkg.CPV.Category) {
			found[pkg.CPV.Category] = true
			slots = append(slots, pkg.CPV.CP()+":"+pkg.Slot.Main)
		}
	}

	status := 0

	for _, category := range categories {
		if !found[category] {
			j.run.error("No installed package in " + category)

			status = refused
		}
	}

	return slots, status
}
