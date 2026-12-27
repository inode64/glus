package updatecmd

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/depclean"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// removeNamed removes the installed packages that glus clean names, and their entries of world, which
// emerge --depclean drops as it removes them. Named, a package of world is removed like any other, only when no
// other installed package needs it; then the guard of removeSelected applies. When a package stays, it tells what
// needs it, as emerge --depclean --verbose writes it, and removes none.
func (j *job) removeNamed() int {
	emerge, found := j.findEmerge()
	if !found {
		return refused
	}

	targets, status := j.namedTargets()
	if status != 0 {
		return status
	}

	options := concat(j.baseArgs, j.excludeArgs, j.emergeOpts)

	simulated, status := j.simulateDepclean(here(), emerge, concat(options, []string{"--verbose"}),
		concat([]string{"--"}, targets))
	if status != 0 || j.run.dryRun || j.run.debug {
		return status
	}

	selection := depclean.Selection(simulated)
	needed := depclean.PulledIn(simulated)

	var kept []string

	for _, target := range targets {
		cpv := strings.TrimPrefix(target, "=")
		if slices.Contains(selection, cpv) {
			continue
		}

		why := "emerge --depclean keeps it"
		if len(needed[cpv]) > 0 {
			why = "needed by " + strings.Join(needed[cpv], "; ")
		}

		kept = append(kept, cpv+": "+why)
	}

	if len(kept) > 0 {
		return j.refuseRemoval("other packages need them", kept)
	}

	return j.removeSelected(here(), emerge, options, selection, concat([]string{"--"}, targets))
}

// namedTargets are the installed packages that the atoms of glus clean match, as =category/name-version. A package
// that a client of this system has, which builds it for the client, stays, as does an atom without packages.
func (j *job) namedTargets() ([]string, int) {
	installed, err := installedPackages(j.sys.root)
	if err != nil {
		j.run.error("Nothing is removed: " + err.Error())

		return nil, refused
	}

	theirs, read := j.clientPackages()
	if !read {
		j.run.error("Nothing is removed: the packages of every client are needed to keep theirs")

		return nil, refused
	}

	var targets, problems []string

	for _, name := range j.set.removals {
		matched, problem := matchingPackages(installed, name)
		if problem != "" {
			problems = append(problems, problem)
		}

		for _, pkg := range matched {
			if slices.Contains(theirs, pkg.CPV.CP()) {
				problems = append(problems, pkg.CPV.String()+": a client of this host has it")
			}

			targets = append(targets, "="+pkg.CPV.String())
		}
	}

	if len(problems) > 0 {
		return nil, j.refuseRemoval("glus clean cannot remove them", problems)
	}

	slices.Sort(targets)

	return slices.Compact(targets), 0
}

// installedPackages are the packages installed in the system at root.
func installedPackages(root string) ([]vdb.Package, error) {
	system, err := fsroot.New(root)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	database, err := vdb.Open(system)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	// Reading the packages takes moments: the run stops between its commands, not within them.
	installed, err := database.Packages(context.Background())
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	return installed, nil
}

// matchingPackages are the installed packages that the atom name matches, or why there are none.
func matchingPackages(installed []vdb.Package, name string) ([]vdb.Package, string) {
	dep, err := atom.ParseDep(name, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return nil, name + ": " + err.Error()
	}

	var matched []vdb.Package

	for _, pkg := range installed {
		if dep.Matches(pkg.Match()) {
			matched = append(matched, pkg)
		}
	}

	if len(matched) == 0 {
		return nil, name + ": no installed package"
	}

	return matched, ""
}

// refuseRemoval tells why the packages that glus clean names stay, and removes none.
func (j *job) refuseRemoval(why string, items []string) int {
	j.run.error("Nothing is removed: " + why + ":")

	for _, item := range items {
		j.run.error("  " + item)
	}

	return refused
}
