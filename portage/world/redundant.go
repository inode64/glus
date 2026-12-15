package world

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

// The directories whose links start services at boot: those of OpenRC's runlevels, and those of the wants and
// requires of systemd's targets.
const (
	runlevelsDir     = "/etc/runlevels"
	systemdSystemDir = "/etc/systemd/system"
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

// bestMatch is the highest installed version that dep matches, the one that emerge --depclean keeps for it, or empty.
func (g *depGraph) bestMatch(dep atom.Dep) string {
	if found, known := g.best[dep.Text]; known {
		return found
	}

	var best *vdb.Package

	for _, pkg := range g.installed[dep.CP()] {
		if dep.Matches(pkg.Match()) && (best == nil || pkg.CPV.Compare(best.CPV) > 0) {
			best = &pkg
		}
	}

	found := ""
	if best != nil {
		found = best.CPV.String()
	}

	g.best[dep.Text] = found

	return found
}

// dependencies are the installed packages that the package cpv needs at run time. As Portage's dynamic
// dependencies, those of its ebuild count while the repository keeps the same version, with the USE flags it was
// built with; else those it was built with. A dependency that cannot be read keeps nothing: what only it needs
// stays selected.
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
			text = current[key]
		}

		tree, err := atom.ParseDepString(text)
		if err != nil {
			g.warnings = append(g.warnings, cpv+": "+key+": "+err.Error())

			continue
		}

		needed, _ := g.resolve(tree.Reduce(enabled), false)
		found = append(found, needed...)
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

// resolve tells the installed packages that a dependency tree, reduced to its USE flags, pulls in. An any-of group
// pulls in its alternative only when one alone is installed: with several, emerge --depclean keeps the one that its
// graph met first, which depends on the order it walks it. strict fails a tree that needs a package that is not
// installed, as an alternative does.
func (g *depGraph) resolve(node atom.Node, strict bool) ([]string, bool) {
	if node.Leaf != "" {
		return g.resolveLeaf(node.Leaf, strict)
	}

	if node.AnyOf {
		var satisfied [][]string

		for _, child := range node.Children {
			if found, ok := g.resolve(child, true); ok {
				satisfied = append(satisfied, found)
			}
		}

		switch len(satisfied) {
		case 0:
			return nil, !strict
		case 1:
			return satisfied[0], true
		default:
			return nil, true
		}
	}

	var found []string

	for _, child := range node.Children {
		needed, ok := g.resolve(child, strict)
		if !ok {
			return nil, false
		}

		found = append(found, needed...)
	}

	return found, true
}

func (g *depGraph) resolveLeaf(text string, strict bool) ([]string, bool) {
	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
	if err != nil {
		g.warnings = append(g.warnings, text+": "+err.Error())

		return nil, !strict
	}

	found := g.bestMatch(dep)
	// A blocker keeps nothing installed, but can rule out an entire alternative.
	if dep.Blocker {
		return nil, !strict || found == ""
	}

	if found == "" {
		return nil, !strict
	}

	return []string{found}, true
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
		text, _, _ := strings.Cut(line, "#")

		dep, err := atom.ParseDep(strings.TrimSpace(text), atom.DepOptions{Wildcards: false, Blockers: false})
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
	prune := &pruning{graph: graph, roots: roots, remaining: map[string]string{}}

	for _, item := range selections {
		prune.remaining[item.entry] = item.pkg
	}

	starts := c.serviceKeeper(graph)
	why := map[string]string{}

	var redundant, kept []selection

	for _, item := range selections {
		err = ctx.Err()
		if err != nil {
			return fmt.Errorf("look for redundant entries: %w", err)
		}

		if reason := cmp.Or(keep(item.entry), starts(item.entry)); reason != "" {
			why[item.entry] = reason
		} else if prune.needed(item) {
			delete(prune.remaining, item.entry)

			redundant = append(redundant, item)
		}
	}

	// A kept entry is told only when the others would keep its package without it.
	for _, item := range selections {
		if why[item.entry] != "" && prune.needed(item) {
			kept = append(kept, item)
		}
	}

	parents := graph.parents(roots, prune.remaining)
	for _, item := range redundant {
		c.addRedundant(item, "redundant: needed by "+parents(item.pkg, item.entry), true)
	}

	for _, item := range kept {
		c.addRedundant(item, "redundant, kept: "+why[item.entry]+"; needed by "+parents(item.pkg, item.entry), false)
	}

	c.report.Warnings = append(c.report.Warnings, graph.warnings...)

	return nil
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
		text, _, _ := strings.Cut(line, "#")
		if name, isSet := strings.CutPrefix(strings.TrimSpace(text), "@"); isSet {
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
func bootDirs(root *fsroot.Root) []string {
	var dirs []string

	for _, parent := range []string{runlevelsDir, systemdSystemDir} {
		entries, err := root.ReadDir(parent)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			name := entry.Name()
			if parent == runlevelsDir || strings.HasSuffix(name, ".wants") || strings.HasSuffix(name, ".requires") {
				dirs = append(dirs, path.Join(parent, name))
			}
		}
	}

	return dirs
}

// services are the real files that the links of bootDirs lead to, by the name of the link.
func services(root *fsroot.Root) map[string]string {
	started := map[string]string{}

	for _, dir := range bootDirs(root) {
		entries, err := root.ReadDir(dir)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			resolved, err := root.Realpath(path.Join(dir, entry.Name()))
			if err == nil && started[resolved] == "" {
				started[resolved] = entry.Name()
			}
		}
	}

	return started
}

// serviceKeeper tells, for an entry of world, the service that its package starts at boot, or nothing.
func (c *checker) serviceKeeper(graph *depGraph) func(entry string) string {
	started := services(c.root)

	return func(entry string) string {
		dep, err := atom.ParseDep(entry, atom.DepOptions{Wildcards: false, Blockers: false})
		if err != nil {
			return ""
		}

		pkg, found := graph.packages[graph.bestMatch(dep)]
		if !found {
			return ""
		}

		service := ""

		// A package whose files cannot be read is taken to start no service.
		_, err = graph.database.Contents(pkg, func(file pkgdb.Entry) error {
			if file.Type == pkgdb.Obj && service == "" {
				service = startedBy(c.root, started, file.Path)
			}

			return nil
		})
		if err != nil || service == "" {
			return ""
		}

		return "the service " + service + " starts at boot"
	}
}

// startedBy is the service that starts the file of a package at boot, or empty. Only init scripts and units are
// resolved, as a link of /lib to /usr/lib may make the file the link leads to another path.
func startedBy(root *fsroot.Root, started map[string]string, file string) string {
	if service := started[file]; service != "" {
		return service
	}

	if !strings.HasPrefix(file, "/etc/init.d/") && !strings.Contains(file, "/systemd/system/") {
		return ""
	}

	resolved, err := root.Realpath(file)
	if err != nil {
		return ""
	}

	return started[resolved]
}
