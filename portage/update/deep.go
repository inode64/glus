package update

import (
	"context"
	"slices"
	"strings"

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

// visit is an installed package whose dependencies are followed, with the atom that led to it, or nil when emerge
// checks the package whatever its slot.
type visit struct {
	dep *atom.Dep
	pkg vdb.Package
}

// choice is the atom that emerge satisfies with one package, or nil for a target that it checks in every slot.
func (t target) choice() *atom.Dep {
	if t.greedy {
		return nil
	}

	return t.dep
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
// emerge --deep follows them, with the USE flags of each package; of a "|| ( )" group, the first member that installed
// packages satisfy is followed, as emerge prefers, or else what all of them ask for.
func (c *Checker) addDependencies(ctx context.Context, targets []target, opts Options) []target {
	dynamic := !opts.recorded && c.dynamicDeps(opts.DynamicDeps)
	seen := map[string]bool{}
	first := func(name string) bool {
		known := seen[name]
		seen[name] = true

		return !known
	}

	queue, read := c.visits(targets, first), 0

	for next := 0; next < len(queue) && ctx.Err() == nil; next++ {
		if next == read && !opts.recorded {
			// Those that the packages before led to are read at once: one by one they take several times as long.
			c.readEbuilds(ctx, installedTargets(queue[read:]))
			read = len(queue)
		}

		item := queue[next]
		trees := c.dependencyTrees(item.pkg, opts.WithBdeps, dynamic)
		targets = append(targets, c.missing(item, trees, opts)...)

		for _, found := range c.dependencies(trees, opts.recorded) {
			name := found.pkg.CPV.String()
			if first(name) {
				queue = append(queue, visit{dep: &found.dep, pkg: found.pkg})
			}

			item, text := found.target()
			if first(name + " " + text) {
				targets = append(targets, item)
			}
		}
	}

	return targets
}

// visits are the installed packages that targets stand for, those that first has not seen.
func (c *Checker) visits(targets []target, first func(name string) bool) []visit {
	var queue []visit

	for _, item := range targets {
		found := c.installedOf(item)
		c.hold(item, found)

		for _, pkg := range found {
			if first(pkg.CPV.String()) {
				queue = append(queue, visit{dep: item.choice(), pkg: pkg})
			}
		}
	}

	return queue
}

// installedTargets are the installed packages of visits as targets.
func installedTargets(visits []visit) []target {
	targets := make([]target, 0, len(visits))
	for index := range visits {
		targets = append(targets, target{dep: nil, installed: &visits[index].pkg, deep: true, greedy: false})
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

// WithDependencies are the installed packages that packages and their dependencies reach, recursively, in the order of
// Installed. The dependencies are those recorded at the installation, which the installed programs use, and those that
// could not be read are in Problems: an ebuild that cannot be read is not one, as it tells nothing of them.
func (c *Checker) WithDependencies(ctx context.Context, packages []vdb.Package, withBdeps bool) []vdb.Package {
	targets := make([]target, 0, len(packages))
	for position := range packages {
		targets = append(targets, target{dep: nil, installed: &packages[position], deep: true, greedy: false})
	}

	opts := Options{
		Deep: true, WithBdeps: withBdeps, IgnoreBuiltSlotOperatorDeps: false, IncludeReverseRebuilds: false,
		DynamicDeps: "", recorded: true,
	}
	reached := map[string]bool{}

	for _, item := range c.addDependencies(ctx, targets, opts) {
		if item.installed != nil {
			reached[item.installed.CPV.String()] = true
		}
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

// dynamicDeps tells whether emerge reads the dependencies of an installed package in its ebuild: unless given, the
// option of its command line, or else the last one of EMERGE_DEFAULT_OPTS, is n.
func (c *Checker) dynamicDeps(given string) bool {
	if given != "" {
		return given != "n"
	}

	const option = "--dynamic-deps"

	words := strings.Fields(c.cfg.Vars["EMERGE_DEFAULT_OPTS"])
	for index, word := range slices.Backward(words) {
		value, attached := strings.CutPrefix(word, option+"=")
		if word == option && index+1 < len(words) {
			value, attached = words[index+1], true
		}

		if attached && value != "" {
			return value != "n"
		}
	}

	return true
}

// dependencyTrees are the dependencies of pkg as emerge reads them. With dynamic they are those that its ebuild names
// today, which an eclass can change after the installation, as when it asks for a newer autoconf, and the recorded
// atoms of the sub-slots that pkg was built against. Otherwise, or without that ebuild, they are the recorded ones.
func (c *Checker) dependencyTrees(pkg vdb.Package, withBdeps, dynamic bool) []atom.Node {
	var trees []atom.Node

	problem := func(key string, err error) {
		c.Problems = append(c.Problems, dependencyProblem(pkg, key, err))
	}

	var own []candidate
	if dynamic {
		own = c.candidates(pkg.CPV.CP(), func(ebuild repo.Ebuild) bool {
			return ebuild.CPV.Compare(pkg.CPV) == 0 && ebuild.Repo.Name == pkg.Repo
		})
	}

	use := strings.Fields(c.db.Var(pkg, "USE"))

	// emerge --deep follows every dependency variable with --with-bdeps=y, as glus.sh ran it.
	for key, recorded := range c.db.Dependencies(pkg, problem) {
		if !followed(key, withBdeps) {
			continue
		}

		if len(own) == 0 {
			trees = append(trees, recorded)

			continue
		}

		current, err := atom.ParseDepString(own[0].ebuild.Dependencies[key])
		if err != nil {
			problem(key+" of ebuild", err)

			continue
		}

		var bindings []string

		trees = append(trees, recordedBindings(recorded, &bindings)...)

		current = current.Reduce(func(flag string) bool { return slices.Contains(use, flag) })
		trees = append(trees, bind(current, bindings))
	}

	return trees
}

// recordedBindings extracts the recorded built sub-slot dependencies from node while preserving any-of groups so an
// already-satisfied alternative does not turn an uninstalled sibling into a required dependency.
func recordedBindings(node atom.Node, bindings *[]string) []atom.Node {
	if node.Leaf != "" {
		if atom.BuiltSubSlot(node.Leaf) {
			*bindings = append(*bindings, node.Leaf)

			return []atom.Node{node}
		}

		return nil
	}

	if node.AnyOf {
		found := false

		for _, text := range node.Leaves() {
			if atom.BuiltSubSlot(text) {
				*bindings = append(*bindings, text)
				found = true
			}
		}

		if found {
			return []atom.Node{node}
		}

		return nil
	}

	var nodes []atom.Node
	for _, child := range node.Children {
		nodes = append(nodes, recordedBindings(child, bindings)...)
	}

	return nodes
}

// bind puts in node each of bindings, the recorded atoms of the sub-slots that a package was built against, in the
// place of the ":=" atom that it comes from: that one alone would take a newer slot, for which emerge has to rebuild
// the package. In a "|| ( )" group emerge does take it.
func bind(node atom.Node, bindings []string) atom.Node {
	if strings.HasSuffix(atom.WithoutFlags(node.Leaf), "=") {
		dep, err := parseLeaf(node.Leaf)

		for _, text := range bindings {
			bound, boundErr := parseLeaf(text)
			if err == nil && boundErr == nil && bound.CP() == dep.CP() && (dep.Slot == "" || dep.Slot == bound.Slot) {
				node.Leaf = text
			}
		}
	}

	if !node.AnyOf {
		node.Children = slices.Clone(node.Children)
		for index, child := range node.Children {
			node.Children[index] = bind(child, bindings)
		}
	}

	return node
}

// dependencies are the installed packages that satisfy trees, the dependencies of a package.
func (c *Checker) dependencies(trees []atom.Node, recorded bool) []dependency {
	found := make([]dependency, 0, len(trees))

	for _, tree := range trees {
		matched, _ := c.satisfying(tree, recorded)
		found = append(found, matched...)
	}

	return found
}

// missing are targets for those of trees, the dependencies of a package, that no installed package satisfies, as when
// one was removed by hand or its ebuild asks for it since the installation: emerge --deep installs them, unless it
// replaces the package, whose new version may not need them, or the atom leaves the package for a newer slot. Those of
// a "|| ( )" group are left out, as its choice between packages that are not installed is not followed.
func (c *Checker) missing(item visit, trees []atom.Node, opts Options) []target {
	if opts.recorded {
		return nil
	}

	found := make([]atom.Dep, 0, len(trees))

	for _, tree := range trees {
		found = append(found, c.unsatisfied(tree)...)
	}

	if len(found) == 0 || c.checkSlot(item.pkg, nil, true).Status.Pending() ||
		(item.dep != nil && item.dep.Slot == "" && len(c.newSlot(item.dep.CP(), item.dep)) > 0) {
		return nil
	}

	targets := make([]target, 0, len(found))
	for index := range found {
		targets = append(targets, target{dep: &found[index], installed: nil, deep: true, greedy: false})
	}

	return targets
}

// unsatisfied are the atoms of node, outside of its "|| ( )" groups, that no installed package satisfies.
func (c *Checker) unsatisfied(node atom.Node) []atom.Dep {
	if node.Leaf == "" {
		var found []atom.Dep

		if !node.AnyOf {
			for _, child := range node.Children {
				found = append(found, c.unsatisfied(child)...)
			}
		}

		return found
	}

	dep, err := parseLeaf(node.Leaf)
	if err != nil {
		return nil
	}

	if _, satisfied := c.matchLeaf(node.Leaf, false); satisfied {
		return nil
	}

	if atom.BuiltSubSlot(node.Leaf) {
		dep.SubSlot = ""
	}

	return []atom.Dep{dep}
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

// A partial all-of group still has installed dependencies to follow, but cannot win an any-of choice. Without a member
// that wins it, as when the ebuild adds to all of them a package that is not installed, emerge chooses by what else it
// installs, and needs in any case the installed packages that every member asks for.
func (c *Checker) satisfying(node atom.Node, recorded bool) ([]dependency, bool) {
	if node.Leaf != "" {
		return c.matchLeaf(node.Leaf, recorded)
	}

	if node.AnyOf {
		var common []dependency

		for index, child := range node.Children {
			matched, satisfied := c.satisfying(child, recorded)
			if satisfied {
				return matched, true
			}

			if index == 0 {
				common = matched
			}

			common = slices.DeleteFunc(common, func(item dependency) bool {
				same := func(other dependency) bool { return other.pkg.CPV == item.pkg.CPV }

				return !slices.ContainsFunc(matched, same)
			})
		}

		return common, false
	}

	var found []dependency

	complete := true

	for _, child := range node.Children {
		matched, satisfied := c.satisfying(child, recorded)
		found = append(found, matched...)
		complete = complete && satisfied
	}

	return found, complete
}

// A blocker pulls in no package, and rules no alternative out: the dep_zapdeps of Portage leaves the blockers out of
// its choice. An atom that package.provided satisfies pulls in none either. With recorded the highest of the installed
// versions that match is taken, as the choice of emerge depends on the ebuilds.
func (c *Checker) matchLeaf(text string, recorded bool) ([]dependency, bool) {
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
		if recorded || (c.held[pkg.CPV.String()] && !c.newer(pkg, &dep)) {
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
