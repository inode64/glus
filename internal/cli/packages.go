package cli

import (
	"fmt"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// ParseAtoms parses the packages named on a command line. A name without a category matches the packages of that
// name in any category, as the applets of portage-utils take it.
func ParseAtoms(args []string) ([]atom.Dep, error) {
	deps := make([]atom.Dep, 0, len(args))

	for _, arg := range args {
		if !strings.Contains(arg, "/") {
			name := strings.TrimLeft(arg, "<>=~")
			arg = arg[:len(arg)-len(name)] + "*/" + name
		}

		dep, err := atom.ParseDep(arg, atom.DepOptions{Wildcards: true, Blockers: false})
		if err != nil {
			return nil, fmt.Errorf("package: %w", err)
		}

		deps = append(deps, dep)
	}

	return deps, nil
}

// Select returns the installed packages that deps match, each once and in the order of installed, and the
// indexes of the deps that match none.
func Select(installed []vdb.Package, deps []atom.Dep) ([]vdb.Package, []int) {
	matched := make([]bool, len(deps))

	var chosen []vdb.Package

	for _, pkg := range installed {
		taken := false

		for index, dep := range deps {
			if dep.Matches(atom.Match{Slot: pkg.Slot, Repo: pkg.Repo, CPV: pkg.CPV}) {
				matched[index], taken = true, true
			}
		}

		if taken {
			chosen = append(chosen, pkg)
		}
	}

	var unmatched []int

	for index, found := range matched {
		if !found {
			unmatched = append(unmatched, index)
		}
	}

	return chosen, unmatched
}

// Claim tells how a package records a path: through the entry for it, as the target of a symbolic link, or as a
// directory above an entry.
func Claim(owner vdb.Ownership) string {
	entry := owner.Entry.Type.String() + " " + Quote(owner.Entry.Path)

	switch {
	case owner.Flags&vdb.FlagParent != 0:
		return "directory above " + entry
	case owner.Flags&vdb.FlagTarget != 0:
		return "target of " + entry + " -> " + Quote(owner.Entry.Target)
	default:
		return entry
	}
}
