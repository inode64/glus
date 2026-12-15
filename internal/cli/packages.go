package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// ErrNoMatch reports a package named on a command line that matches no installed package.
var ErrNoMatch = errors.New("no installed package matches")

// anyCategory stands in for the category of a name with a version and without a category while it is parsed: the
// atoms of Portage take "*" for a category without a version alone.
const anyCategory = "any"

// ParseAtoms parses the packages named on a command line. A name without a category matches the packages of that
// name in any category, as the applets of portage-utils take it, with a version too, as >=portage-3.0.
func ParseAtoms(args []string) ([]atom.Dep, error) {
	deps := make([]atom.Dep, 0, len(args))

	for _, arg := range args {
		name := strings.TrimLeft(arg, "<>=~")
		operator := arg[:len(arg)-len(name)]
		nameVersion, _, _ := strings.Cut(name, ":")
		anywhere := !strings.Contains(nameVersion, "/")

		switch {
		case anywhere && operator == "":
			arg = "*/" + name
		case anywhere:
			arg = operator + anyCategory + "/" + name
		}

		dep, err := atom.ParseDep(arg, atom.DepOptions{Wildcards: true, Blockers: false})
		if err != nil {
			return nil, fmt.Errorf("package: %w", err)
		}

		if anywhere && operator != "" {
			dep.Category, dep.Wildcard, dep.Text = "*", true, operator+"*/"+name
		}

		deps = append(deps, dep)
	}

	return deps, nil
}

// Choose returns the installed packages that deps match, every one without deps, and fails with ErrNoMatch on the
// first of args, the words that deps were parsed from, that matches none.
func Choose(installed []vdb.Package, deps []atom.Dep, args []string) ([]vdb.Package, error) {
	if len(deps) == 0 {
		return installed, nil
	}

	chosen, unmatched := Select(installed, deps)
	if len(unmatched) > 0 {
		return nil, fmt.Errorf("%w %s", ErrNoMatch, args[unmatched[0]])
	}

	return chosen, nil
}

// Select returns the installed packages that deps match, each once and in the order of installed, and the
// indexes of the deps that match none.
func Select(installed []vdb.Package, deps []atom.Dep) ([]vdb.Package, []int) {
	matched := make([]bool, len(deps))

	var chosen []vdb.Package

	for _, pkg := range installed {
		taken := false

		for index, dep := range deps {
			if dep.Matches(pkg.Match()) {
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
func Claim(owner pkgdb.Ownership) string {
	entry := owner.Entry.Type.String() + " " + Quote(owner.Entry.Path)

	switch {
	case owner.Flags&pkgdb.FlagParent != 0:
		return "directory above " + entry
	case owner.Flags&pkgdb.FlagTarget != 0:
		return "target of " + entry + " -> " + Quote(owner.Entry.Target)
	default:
		return entry
	}
}
