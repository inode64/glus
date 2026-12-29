package update

import (
	"slices"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

// dependency is an installed package that satisfies a dependency, with the atom that names it. A held one stays
// whatever ebuild the atom matches.
type dependency struct {
	pkg  vdb.Package
	dep  atom.Dep
	held bool
}

// target is what to check of the dependency, and the atom that tells it apart from the others of its package. An atom
// without a slot may take a newer slot than the installed ones, and one with a slot keeps to it, whatever another atom
// of the package takes.
func (d *dependency) target() (target, string) {
	if d.dep.Slot != "" || d.held {
		return target{dep: nil, installed: &d.pkg, deep: true, greedy: false}, ""
	}

	return target{dep: &d.dep, installed: &d.pkg, deep: true, greedy: false}, d.dep.String()
}

// addDependencies adds the installed packages that the dependencies of the targets reach, recursively, as
// emerge --deep follows them. The dependencies are those each package recorded when it was installed, with its
// USE flags; of a "|| ( )" group, the first member that installed packages satisfy is followed, as emerge prefers.
func (c *Checker) addDependencies(targets []target, withBdeps bool) []target {
	seen := map[string]bool{}
	first := func(name string) bool {
		known := seen[name]
		seen[name] = true

		return !known
	}

	var queue []vdb.Package

	for _, item := range targets {
		found := c.installedOf(item)
		c.hold(item, found)

		for _, pkg := range found {
			if first(pkg.CPV.String()) {
				queue = append(queue, pkg)
			}
		}
	}

	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]

		for _, found := range c.dependencies(pkg, withBdeps) {
			name := found.pkg.CPV.String()
			if first(name) {
				queue = append(queue, found.pkg)
			}

			item, text := found.target()
			if first(name + " " + text) {
				targets = append(targets, item)
			}
		}
	}

	return targets
}

// hold notes the installed versions that a target stands for. Only an atom that names a slot or a version keeps a
// package that another atom would replace, and one without a slot leaves it for a newer slot.
func (c *Checker) hold(item target, found []vdb.Package) {
	if item.dep == nil || item.dep.Slot == "" &&
		(item.dep.Op == atom.OpNone || len(c.newSlot(item.dep.CP(), item.dep)) > 0) {
		return
	}

	for _, pkg := range found {
		c.held[pkg.CPV.String()] = true
	}
}

// WithDependencies are the installed packages that packages and their recorded dependencies reach, recursively, as
// emerge --deep follows them, in the order of Installed. The dependencies that could not be read are in Problems.
func (c *Checker) WithDependencies(packages []vdb.Package, withBdeps bool) []vdb.Package {
	targets := make([]target, 0, len(packages))
	for position := range packages {
		targets = append(targets, target{dep: nil, installed: &packages[position], deep: true, greedy: false})
	}

	reached := map[string]bool{}
	for _, item := range c.addDependencies(targets, withBdeps) {
		reached[item.installed.CPV.String()] = true
	}

	return slices.DeleteFunc(slices.Clone(c.installed), func(pkg vdb.Package) bool {
		return !reached[pkg.CPV.String()]
	})
}

// installedOf are the installed packages a target stands for: those its atom matches, and of an atom of a set only
// the one that emerge chooses, as checkTarget checks it.
func (c *Checker) installedOf(item target) []vdb.Package {
	if item.installed != nil {
		return []vdb.Package{*item.installed}
	}

	found := c.installedMatches(*item.dep)
	if !item.greedy && len(found) > 0 {
		return c.chosen(found, item.dep)
	}

	return found
}

// installedMatches are the installed packages that dep matches.
func (c *Checker) installedMatches(dep atom.Dep) []vdb.Package {
	var found []vdb.Package

	for _, pkg := range c.byCP[dep.CP()] {
		if dep.Matches(pkg.Match()) {
			found = append(found, pkg)
		}
	}

	return found
}

// highest is the package of the highest version among pkgs, or none when pkgs are empty.
func highest(pkgs []vdb.Package) []vdb.Package {
	if len(pkgs) == 0 {
		return nil
	}

	return []vdb.Package{slices.MaxFunc(pkgs, func(a, b vdb.Package) int { return a.CPV.Compare(b.CPV) })}
}

// dependencies are the installed packages that satisfy the recorded dependencies of pkg.
func (c *Checker) dependencies(pkg vdb.Package, withBdeps bool) []dependency {
	var found []dependency

	problem := func(key string, err error) {
		c.Problems = append(c.Problems, dependencyProblem(pkg, key, err))
	}

	// emerge --deep follows every dependency variable with --with-bdeps=y, as glus.sh ran it.
	for key, tree := range c.db.Dependencies(pkg, problem) {
		if !followed(key, withBdeps) {
			continue
		}

		matched, _ := c.satisfying(tree)
		found = append(found, matched...)
	}

	return found
}

// followed tells whether emerge follows the dependency variable key: those of the build only with --with-bdeps.
func followed(key string, withBdeps bool) bool {
	return withBdeps || key != "DEPEND" && key != "BDEPEND"
}

// dependencyProblem words why the dependency variable key of pkg could not be read.
func dependencyProblem(pkg vdb.Package, key string, err error) string {
	return pkg.CPV.String() + ": " + key + ": " + err.Error()
}

// parseLeaf parses an atom of a dependency, which may be a blocker.
func parseLeaf(text string) (atom.Dep, error) {
	return atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
}

// A partial all-of group still has installed dependencies to follow, but cannot win an any-of choice.
func (c *Checker) satisfying(node atom.Node) ([]dependency, bool) {
	if node.Leaf != "" {
		return c.matchLeaf(node.Leaf)
	}

	if node.AnyOf {
		for _, child := range node.Children {
			if matched, satisfied := c.satisfying(child); satisfied {
				return matched, true
			}
		}

		return nil, false
	}

	var found []dependency

	complete := true

	for _, child := range node.Children {
		matched, satisfied := c.satisfying(child)
		found = append(found, matched...)
		complete = complete && satisfied
	}

	return found, complete
}

// A blocker pulls in no package, and rules no alternative out: the dep_zapdeps of Portage leaves the blockers out of
// its choice. An atom that package.provided satisfies pulls in none either.
func (c *Checker) matchLeaf(text string) ([]dependency, bool) {
	dep, err := parseLeaf(text)
	if err != nil {
		return nil, false
	}

	if dep.Blocker || c.cfg.Provided(dep) {
		return nil, true
	}

	// The sub-slot of "dev-libs/icu:0/77=" is the one that the package was built against, which an update of the
	// dependency alone leaves behind: emerge then rebuilds the package against the version it chooses in the slot,
	// as its _slot_operator_unsatisfied_probe finds through the ":=" of the ebuild.
	if atom.BuiltSubSlot(text) {
		dep.SubSlot = ""
	}

	matched := c.installedMatches(dep)
	if len(matched) == 0 {
		return nil, false
	}

	for _, pkg := range highest(matched) {
		if c.held[pkg.CPV.String()] && !c.newer(pkg, &dep) {
			return []dependency{{pkg: pkg, dep: dep, held: true}}, true
		}
	}

	var found []dependency
	for _, pkg := range c.chosen(matched, &dep) {
		found = append(found, dependency{pkg: pkg, dep: dep, held: false})
	}

	return found, true
}

// newer reports whether a visible ebuild that dep matches is newer than pkg. Without one, emerge satisfies dep with
// pkg when a target already holds it, even if the ebuild of pkg is gone: the first pass of
// _wrapped_select_pkg_highest_available_imp, find_existing_node, looks among the packages of the graph.
func (c *Checker) newer(pkg vdb.Package, dep *atom.Dep) bool {
	best := bestVisible(c.candidates(dep.CP(), func(ebuild repo.Ebuild) bool { return dep.Matches(ebuild.Match()) }))

	return best != nil && best.CPV.Compare(pkg.CPV) > 0
}

// chosen is the installed package of matched, those that dep matches, that emerge takes for dep, an atom of a set or
// of a dependency, as its _wrapped_select_pkg_highest_available_imp does: the highest of the visible ebuilds and of
// the installed versions. Once an ebuild is visible, it leaves out an installed version that is masked, or whose
// own ebuild is gone or masked, as one that an update replaces. An ebuild stands for the installed version of its
// slot; in another slot, the highest installed version stays, and newSlot tells the ebuild.
func (c *Checker) chosen(matched []vdb.Package, dep *atom.Dep) []vdb.Package {
	// With only one match every choice leads to it. Leave its ebuilds for readEbuilds to read in parallel.
	if len(matched) == 1 {
		return matched
	}

	best := bestVisible(c.candidates(dep.CP(), func(ebuild repo.Ebuild) bool { return dep.Matches(ebuild.Match()) }))
	if best == nil {
		return highest(matched)
	}

	visible := highest(slices.DeleteFunc(slices.Clone(matched), c.replaceable))
	if len(visible) > 0 && visible[0].CPV.Compare(best.CPV) >= 0 {
		return visible
	}

	for _, pkg := range matched {
		if pkg.Slot.Main == best.Slot.Main {
			return []vdb.Package{pkg}
		}
	}

	return highest(matched)
}
