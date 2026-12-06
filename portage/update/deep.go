package update

import (
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// addDependencies adds the installed packages that the dependencies of the targets reach, recursively, as
// emerge --deep follows them. The dependencies are those each package recorded when it was installed, with its
// USE flags; of a "|| ( )" group, the first member that installed packages satisfy is followed, as emerge prefers.
func (c *Checker) addDependencies(targets []target) []target {
	seen := map[string]bool{}

	var queue []vdb.Package

	for _, item := range targets {
		for _, pkg := range c.installedOf(item) {
			if !seen[pkg.CPV.String()] {
				seen[pkg.CPV.String()] = true
				queue = append(queue, pkg)
			}
		}
	}

	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]

		for _, dep := range c.dependencies(pkg) {
			if seen[dep.CPV.String()] {
				continue
			}

			seen[dep.CPV.String()] = true
			queue = append(queue, dep)
			targets = append(targets, target{dep: nil, installed: &dep, deep: true})
		}
	}

	return targets
}

// installedOf are the installed packages a target stands for.
func (c *Checker) installedOf(item target) []vdb.Package {
	if item.installed != nil {
		return []vdb.Package{*item.installed}
	}

	var found []vdb.Package

	for _, pkg := range c.byCP[item.dep.CP()] {
		if item.dep.Matches(installedMatch(pkg)) {
			found = append(found, pkg)
		}
	}

	return found
}

// dependencies are the installed packages that satisfy the recorded dependencies of pkg.
func (c *Checker) dependencies(pkg vdb.Package) []vdb.Package {
	use := strings.Fields(c.db.Var(pkg, "USE"))
	enabled := func(flag string) bool { return slices.Contains(use, flag) }

	var found []vdb.Package

	// emerge --deep follows every dependency variable with --with-bdeps=y, as glus.sh ran it.
	for _, key := range vdb.DependencyKeys() {
		tree, err := atom.ParseDepString(c.db.Var(pkg, key))
		if err != nil {
			c.Problems = append(c.Problems, pkg.CPV.String()+": "+key+": "+err.Error())

			continue
		}

		found = append(found, c.satisfying(tree.Reduce(enabled))...)
	}

	return found
}

// satisfying are the installed packages that a dependency group pulls in: every member's of an all-of group,
// the first satisfied member's of an any-of group.
func (c *Checker) satisfying(node atom.Node) []vdb.Package {
	if node.Leaf != "" {
		return c.matchLeaf(node.Leaf)
	}

	var found []vdb.Package

	for _, child := range node.Children {
		matched := c.satisfying(child)
		if node.AnyOf && len(matched) > 0 {
			return matched
		}

		found = append(found, matched...)
	}

	return found
}

// matchLeaf are the installed packages an atom of a dependency matches; a blocker matches none.
func (c *Checker) matchLeaf(text string) []vdb.Package {
	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
	if err != nil || dep.Blocker {
		return nil
	}

	var found []vdb.Package

	for _, pkg := range c.byCP[dep.CP()] {
		if dep.Matches(installedMatch(pkg)) {
			found = append(found, pkg)
		}
	}

	return found
}
