package world

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

// runtimeKeys are the dependencies that keep a package installed after the build: emerge --depclean keeps the
// build ones too, but emerge -uD @world does not update them, so a selection that only they need would age.
func runtimeKeys() []string {
	return []string{"RDEPEND", "PDEPEND", "IDEPEND"}
}

// depGraph holds the installed packages, by category/name-version, and what each one needs at run time.
type depGraph struct {
	cfg       *config.Config
	database  *vdb.DB
	installed map[string][]vdb.Package
	best      map[string]string
	deps      map[string][]string
	packages  map[string]vdb.Package
	warnings  []string
}

func newDepGraph(ctx context.Context, cfg *config.Config, root *fsroot.Root) (*depGraph, error) {
	database, err := vdb.Open(root)
	if err != nil {
		return nil, err
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, err
	}

	byCPV := make(map[string]vdb.Package, len(packages))
	for _, pkg := range packages {
		byCPV[pkg.CPV.String()] = pkg
	}

	return &depGraph{
		cfg: cfg, database: database, installed: vdb.ByCP(packages), best: map[string]string{},
		deps: map[string][]string{}, packages: byCPV, warnings: nil,
	}, nil
}

// bestMatch is the installed version that emerge --depclean keeps for dep, or empty: the highest that dep matches, but
// for those that an update would replace, while another one stays.
func (g *depGraph) bestMatch(dep atom.Dep) string {
	if found, known := g.best[dep.Text]; known {
		return found
	}

	matched := slices.DeleteFunc(slices.Clone(g.installed[dep.CP()]), func(pkg vdb.Package) bool {
		return !dep.Matches(pkg.Match())
	})
	slices.SortFunc(matched, func(a, b vdb.Package) int { return b.CPV.Compare(a.CPV) })

	found := ""

	if len(matched) > 0 {
		found = matched[0].CPV.String()
	}

	if len(matched) > 1 {
		stays := slices.IndexFunc(matched, func(pkg vdb.Package) bool { return !g.replaceable(pkg) })
		found = matched[max(stays, 0)].CPV.String()
	}

	g.best[dep.Text] = found

	return found
}

// replaceable reports whether pkg is masked, or its own ebuild is gone or masked, as the _equiv_ebuild_visible of
// Portage tells. An ebuild whose metadata could not be read is there.
func (g *depGraph) replaceable(pkg vdb.Package) bool {
	value := func(name string) string { return g.database.Var(pkg, name) }
	if len(g.cfg.InstalledMasks(pkg.Match(), value("EAPI"), value("LICENSE"), strings.Fields(value("USE")))) > 0 {
		return true
	}

	dep, err := atom.ParseDep("="+pkg.CPV.String(), atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return false
	}

	ebuilds, errs := g.cfg.Repos().MatchingEbuilds(dep)

	return len(errs) == 0 && !slices.ContainsFunc(ebuilds, func(ebuild repo.Ebuild) bool {
		return ebuild.Stale || len(g.cfg.EbuildMasks(ebuild)) == 0
	})
}

// dependencies are the installed packages that the package cpv needs at run time. As Portage's dynamic
// dependencies, those of its ebuild count while the repository keeps the same version, with the USE flags it was
// built with and the slots it was built against; else those it was built with. A dependency that cannot be read keeps
// nothing: what only it needs stays selected.
func (g *depGraph) dependencies(cpv string) []string {
	if found, known := g.deps[cpv]; known {
		return found
	}

	pkg := g.packages[cpv]
	use := strings.Fields(g.database.Var(pkg, "USE"))
	enabled := func(flag string) bool { return slices.Contains(use, flag) }
	current := g.ebuildDependencies(pkg)

	var found []string

	for _, key := range runtimeKeys() {
		text := g.database.Var(pkg, key)
		if current != nil {
			text = current[key] + " " + strings.Join(built(text, enabled), " ")
		}

		tree, err := atom.ParseDepString(text)
		if err != nil {
			g.warnings = append(g.warnings, cpv+": "+key+": "+err.Error())

			continue
		}

		found = append(found, g.needs(tree.Reduce(enabled))...)
	}

	slices.Sort(found)
	found = slices.DeleteFunc(slices.Compact(found), func(other string) bool { return other == cpv })
	g.deps[cpv] = found

	return found
}

// ebuildDependencies are the dependencies of the ebuild of the same version in the repository that pkg came from,
// or nil without a current cache entry for it.
func (g *depGraph) ebuildDependencies(pkg vdb.Package) map[string]string {
	if pkg.Repo == "" {
		return nil
	}

	dep, err := atom.ParseDep("="+pkg.CPV.String()+"::"+pkg.Repo, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return nil
	}

	ebuilds, errs := g.cfg.Repos().MatchingEbuilds(dep)
	if len(errs) > 0 || len(ebuilds) != 1 || ebuilds[0].Stale {
		return nil
	}

	return ebuilds[0].Dependencies
}

// built are the atoms of text, a recorded dependency, with the slot that the package was built against.
func built(text string, enabled func(flag string) bool) []string {
	tree, err := atom.ParseDepString(text)
	if err != nil {
		return nil
	}

	return slices.DeleteFunc(tree.Reduce(enabled).Leaves(), func(leaf string) bool { return !atom.BuiltSubSlot(leaf) })
}

// needs are the installed packages that a dependency tree, reduced to its USE flags, pulls in. A dependency that
// nothing installed satisfies pulls in none.
func (g *depGraph) needs(tree atom.Node) []string {
	var deps []atom.Dep

	pending := []atom.Node{tree}
	for len(pending) > 0 {
		node := pending[0]
		pending = pending[1:]

		if node.AnyOf || node.Leaf != "" {
			satisfied, _ := g.resolve(node)
			deps = append(deps, satisfied...)
		} else {
			pending = append(pending, node.Children...)
		}
	}

	return g.fewest(deps)
}

// fewest are the installed packages that satisfy deps, the atoms that a package needs all: the best match of each,
// but for one whose atoms the others chosen satisfy too, from the lowest version up, as the _minimize_children of
// Portage leaves it out.
func (g *depGraph) fewest(deps []atom.Dep) []string {
	var chosen []string

	for _, dep := range deps {
		if cpv := g.bestMatch(dep); cpv != "" && !slices.Contains(chosen, cpv) {
			chosen = append(chosen, cpv)
		}
	}

	slices.SortFunc(chosen, func(a, b string) int { return g.packages[a].CPV.Compare(g.packages[b].CPV) })

	for _, cpv := range slices.Clone(chosen) {
		others := slices.DeleteFunc(slices.Clone(chosen), func(other string) bool { return other == cpv })

		alone := slices.ContainsFunc(deps, func(dep atom.Dep) bool {
			return dep.Matches(g.packages[cpv].Match()) && !slices.ContainsFunc(others, func(other string) bool {
				return dep.Matches(g.packages[other].Match())
			})
		})
		if !alone {
			chosen = others
		}
	}

	return chosen
}

// resolve tells the atoms of node, reduced to its USE flags, that keep an installed package, and whether all that it
// needs is installed. An any-of group gives its alternative only when one alone is installed: with several, emerge
// --depclean keeps the one that its graph met first, which depends on the order it walks it.
func (g *depGraph) resolve(node atom.Node) ([]atom.Dep, bool) {
	if node.Leaf != "" {
		return g.resolveLeaf(node.Leaf)
	}

	if node.AnyOf {
		var satisfied [][]atom.Dep

		for _, child := range node.Children {
			if found, ok := g.resolve(child); ok {
				satisfied = append(satisfied, found)
			}
		}

		if len(satisfied) == 1 {
			return satisfied[0], true
		}

		return nil, len(satisfied) > 0
	}

	var found []atom.Dep

	for _, child := range node.Children {
		needed, ok := g.resolve(child)
		if !ok {
			return nil, false
		}

		found = append(found, needed...)
	}

	return found, true
}

func (g *depGraph) resolveLeaf(text string) ([]atom.Dep, bool) {
	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
	if err != nil {
		g.warnings = append(g.warnings, text+": "+err.Error())

		return nil, false
	}

	// A blocker keeps nothing installed, and rules no alternative out: the dep_zapdeps of Portage leaves the blockers
	// out of its choice.
	if dep.Blocker {
		return nil, true
	}

	if g.bestMatch(dep) == "" {
		return nil, false
	}

	return []atom.Dep{dep}, true
}

// reachable are the packages that roots need at run time, themselves included.
func (g *depGraph) reachable(roots []string) map[string]bool {
	seen := map[string]bool{}
	pending := slices.Clone(roots)

	for len(pending) > 0 {
		cpv := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		if seen[cpv] {
			continue
		}

		seen[cpv] = true
		pending = append(pending, g.dependencies(cpv)...)
	}

	return seen
}

// selection is an entry of world with the installed package that it keeps.
type selection struct {
	entry, pkg string
	line       int
}

// selections are the entries of the world file that keep an installed package, in their order.
func (g *depGraph) selections(lines []string) []selection {
	var selections []selection

	for index, line := range lines {
		dep, err := atom.ParseDep(entryOf(line), atom.DepOptions{Wildcards: false, Blockers: false})
		if err != nil {
			continue
		}

		if pkg := g.bestMatch(dep); pkg != "" {
			selections = append(selections, selection{entry: dep.Text, pkg: pkg, line: index + 1})
		}
	}

	return selections
}

// pruning takes entries out of world: roots are the packages that no entry can remove, with the set that keeps
// each, and remaining the entries still in, with their packages.
type pruning struct {
	graph     *depGraph
	roots     map[string]string
	remaining map[string]string
}

func newPruning(graph *depGraph, roots map[string]string, selections []selection) *pruning {
	remaining := make(map[string]string, len(selections))
	for _, item := range selections {
		remaining[item.entry] = item.pkg
	}

	return &pruning{graph: graph, roots: roots, remaining: remaining}
}

// needed tells whether the package of item stays needed without its entry.
func (p *pruning) needed(item selection) bool {
	delete(p.remaining, item.entry)

	found := p.graph.reachable(rootsWith(p.roots, p.remaining))[item.pkg]
	p.remaining[item.entry] = item.pkg

	return found
}

// redundant adds to the report the entries of the world file whose packages other selections need at run time:
// @system, @profile, the sets of world_sets and the rest of world. They are taken out one at a time, each with
// those before it still out, so that two entries that only keep each other do not both go. keep tells why an entry
// stays although it is redundant; so does a service of its package that starts at boot.
func (c *checker) redundant(ctx context.Context, lines, sets []string, keep func(entry string) string) error {
	graph, err := newDepGraph(ctx, c.cfg, c.root)
	if err != nil {
		return err
	}

	roots, err := c.fixedRoots(graph, sets)
	if err != nil {
		return err
	}

	selections := graph.selections(lines)
	prune := newPruning(graph, roots, selections)

	started, err := services(c.root)
	if err != nil {
		return fmt.Errorf("check boot services: %w", err)
	}

	why := map[string]string{}

	var redundant []selection

	for _, item := range selections {
		err = ctx.Err()
		if err != nil {
			return fmt.Errorf("look for redundant entries: %w", err)
		}

		if reason := keep(item.entry); reason != "" {
			why[item.entry] = reason

			continue
		}

		if !prune.needed(item) {
			continue
		}

		reason, err := graph.bootService(c.root, started, item)
		if err != nil {
			return fmt.Errorf("check boot services: %w", err)
		}

		if reason != "" {
			why[item.entry] = reason

			continue
		}

		delete(prune.remaining, item.entry)

		redundant = append(redundant, item)
	}

	c.reportRedundant(prune, selections, redundant, why)

	return nil
}

func (c *checker) reportRedundant(prune *pruning, selections, redundant []selection, why map[string]string) {
	parents := prune.graph.parents(prune.roots, prune.remaining)
	for _, item := range redundant {
		c.addRedundant(item, "redundant: needed by "+parents(item.pkg, item.entry), true)
	}

	// A kept entry is told only when the others would keep its package without it.
	for _, item := range selections {
		if reason := why[item.entry]; reason != "" && prune.needed(item) {
			c.addRedundant(item, "redundant, kept: "+reason+"; needed by "+parents(item.pkg, item.entry), false)
		}
	}

	c.report.Warnings = append(c.report.Warnings, prune.graph.warnings...)
}

func (c *checker) addRedundant(item selection, reason string, removable bool) {
	c.report.Findings = append(c.report.Findings, Finding{
		File: config.WorldFile, Line: item.line, Entry: item.entry, Reason: reason, Removable: removable,
		Removed: false, Redundant: true, Kept: !removable,
	})
}

// fixedRoots are the packages, with the set that keeps each, that no entry of the world file can remove: those of
// @system, @profile and the sets of world_sets.
func (c *checker) fixedRoots(graph *depGraph, sets []string) (map[string]string, error) {
	roots := map[string]string{}
	names := []string{config.SetSystem, config.SetProfile}

	for _, line := range sets {
		if name, isSet := strings.CutPrefix(entryOf(line), "@"); isSet {
			names = append(names, name)
		}
	}

	for _, name := range names {
		deps, err := c.cfg.Set(name)
		if err != nil {
			return nil, err
		}

		for _, dep := range deps {
			if pkg := graph.bestMatch(dep); pkg != "" && roots[pkg] == "" {
				roots[pkg] = "@" + name
			}
		}
	}

	return roots, nil
}

// rootsWith are the packages of roots and those of the remaining entries.
func rootsWith(roots, remaining map[string]string) []string {
	list := make([]string, 0, len(roots)+len(remaining))
	for pkg := range roots {
		list = append(list, pkg)
	}

	for _, pkg := range remaining {
		list = append(list, pkg)
	}

	return list
}

// parents tells what needs a package once the redundant entries are gone, besides the entry of world that asks:
// the sets and entries that select it, and the packages that need it, as category/name.
func (g *depGraph) parents(roots, remaining map[string]string) func(pkg, entry string) string {
	selectors := map[string][]string{}
	for pkg, set := range roots {
		selectors[pkg] = append(selectors[pkg], set)
	}

	for selected, pkg := range remaining {
		selectors[pkg] = append(selectors[pkg], selected)
	}

	needers := map[string][]string{}

	for pkg := range g.reachable(rootsWith(roots, remaining)) {
		for _, dep := range g.dependencies(pkg) {
			needers[dep] = append(needers[dep], g.packages[pkg].CPV.CP())
		}
	}

	return func(pkg, entry string) string {
		list := slices.DeleteFunc(slices.Sorted(slices.Values(selectors[pkg])), func(selector string) bool {
			return selector == entry
		})

		return strings.Join(append(list, slices.Compact(slices.Sorted(slices.Values(needers[pkg])))...), ", ")
	}
}

// bootDirs are the directories whose links start services at boot.
func bootDirs(root *fsroot.Root) ([]string, error) {
	var dirs []string

	for _, parent := range []string{initsys.Runlevels, initsys.Units} {
		entries, err := root.ReadDir(parent)
		if err != nil && !fsroot.Absent(err) {
			return nil, err
		}

		for _, entry := range entries {
			name := entry.Name()
			if parent == initsys.Runlevels || initsys.StartsUnits(name) {
				dirs = append(dirs, path.Join(parent, name))
			}
		}
	}

	return dirs, nil
}

// services are the real files that the links of bootDirs lead to, by the name of the link.
func services(root *fsroot.Root) (map[string]string, error) {
	dirs, err := bootDirs(root)
	if err != nil {
		return nil, err
	}

	started := map[string]string{}

	for _, dir := range dirs {
		entries, err := root.ReadDir(dir)
		if err != nil && !fsroot.Absent(err) {
			return nil, err
		}

		for _, entry := range entries {
			resolved, err := root.Realpath(path.Join(dir, entry.Name()))
			if err != nil && !fsroot.Absent(err) {
				return nil, err
			}

			if err == nil && started[resolved] == "" {
				started[resolved] = entry.Name()
			}
		}
	}

	return started, nil
}

// bootService tells why the installed package selected by item must stay in world.
func (g *depGraph) bootService(root *fsroot.Root, started map[string]string, item selection) (string, error) {
	if len(started) == 0 {
		return "", nil
	}

	service := ""

	skipped, err := g.database.Contents(g.packages[item.pkg], func(file pkgdb.Entry) error {
		if file.Type != pkgdb.Obj || service != "" {
			return nil
		}

		var resolveErr error

		service, resolveErr = startedBy(root, started, file.Path)

		return resolveErr
	})
	switch {
	case service != "":
		return "the service " + service + " starts at boot", nil
	case err != nil:
		return "", err
	case skipped > 0:
		return "", fmt.Errorf("%s: %w", item.pkg, vdb.ErrMalformed)
	default:
		return "", nil
	}
}

// startedBy is the service that starts the file of a package at boot, or empty. Only init scripts and units are
// resolved, as a link of /lib to /usr/lib may make the file the link leads to another path.
func startedBy(root *fsroot.Root, started map[string]string, file string) (string, error) {
	if service := started[file]; service != "" {
		return service, nil
	}

	if !strings.HasPrefix(file, "/etc/init.d/") && !strings.Contains(file, "/systemd/system/") {
		return "", nil
	}

	resolved, err := root.Realpath(file)
	if err != nil && !fsroot.Absent(err) {
		return "", err
	}

	return started[resolved], nil
}
