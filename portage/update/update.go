// Package update tells which installed packages emerge would update, as emerge --update --pretend would, from the
// ebuild repositories and the configuration, without running emerge or any ebuild. It chooses versions as emerge
// does, by visibility and slot, but does not resolve the dependencies of the new versions.
package update

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

// Status is what emerge would do with a package slot.
type Status uint8

// Statuses, with the letters emerge prints for them.
const (
	// StatusCurrent: the installed version is the one emerge would choose.
	StatusCurrent Status = iota + 1
	// StatusUpdate (U): a newer version is visible in the slot.
	StatusUpdate
	// StatusDowngrade (UD): the installed version is masked, or its ebuild is gone or masked, and an older one is
	// visible, or the target only matches an older one.
	StatusDowngrade
	// StatusNewSlot (NS): the best visible version is in a slot that is not installed, of a package that is.
	StatusNewSlot
	// StatusNew (N): a target that is not installed.
	StatusNew
	// StatusUnavailable: no visible version could replace or install it.
	StatusUnavailable
	// StatusRebuild (R): a recorded slot-operator dependency needs a different sub-slot, or the target does not match
	// the installed version as it was built, such as one of another repository.
	StatusRebuild
)

// Set labels of a result.
const (
	LabelWorld  = "world"
	LabelSystem = "system"
)

// ErrNoMatch reports a target that matches no installed package and no ebuild.
var ErrNoMatch = errors.New("no package matches")

// Hidden is a version newer than the chosen one that emerge would not install, and why.
type Hidden struct {
	Masks  []config.Mask
	Ebuild repo.Ebuild
}

// Result is what emerge would do with one slot of a package.
type Result struct {
	CP   string
	Slot string
	// Installed is the installed version, nil for StatusNew and StatusNewSlot.
	Installed *vdb.Package
	// Best is the version emerge would choose, nil when none is visible.
	Best *repo.Ebuild
	// InstalledMasks tell why the installed version is masked.
	InstalledMasks []config.Mask
	// Hidden are the newer versions of the slot that are masked.
	Hidden []Hidden
	// Labels name the sets, world and system, that hold the package.
	Labels []string
	// RebuildReasons name the recorded dependencies whose sub-slots changed.
	RebuildReasons []string
	Status         Status
	// Deep is set for a package that only the dependencies of the targets reach.
	Deep bool
	// NoEbuild is set when no repository has an ebuild of the slot any more.
	NoEbuild bool
	// Unread is set when the metadata of some ebuild of the package could not be read, which emerge regenerates:
	// the status may be wrong, and NoEbuild may be set for a slot whose ebuild is there.
	Unread bool
}

// SlotAtom is the atom of the slot of the result, as "dev-lang/python:3.12", or of its package without a slot.
func (r Result) SlotAtom() string {
	if r.Slot == "" {
		return r.CP
	}

	return r.CP + ":" + r.Slot
}

// Checker compares installed packages with the repositories.
type Checker struct {
	cfg     *config.Config
	db      *vdb.DB
	byCP    map[string][]vdb.Package
	ebuilds map[string][]candidate
	// unread holds the packages with ebuilds whose metadata could not be read.
	unread map[string]bool
	// held are the installed versions that a target with a slot or a version stands for.
	held      map[string]bool
	installed []vdb.Package
	// Problems are the reasons an answer may be wrong, such as ebuilds without metadata.
	Problems []string
	// Warnings are what the answers lack without being wrong, such as the world labels when the world file
	// cannot be read.
	Warnings []string
	world    []atom.Dep
	system   []atom.Dep
}

// candidate is an ebuild with what masks it.
type candidate struct {
	masks  []config.Mask
	ebuild repo.Ebuild
}

// target is an installed package, with the atom of the dependency without a slot that reached it, or an atom to
// check.
type target struct {
	dep       *atom.Dep
	installed *vdb.Package
	deep      bool
	// greedy tells an atom given as an argument, not by a set: as emerge's on its command line, it matches every
	// installed slot.
	greedy bool
}

// cp is the package that the target checks.
func (t target) cp() string {
	if t.installed != nil {
		return t.installed.CPV.CP()
	}

	return t.dep.CP()
}

// New reads the installed packages and the configuration of the system mounted at root.
func New(ctx context.Context, root *fsroot.Root) (*Checker, error) {
	cfg, err := config.Load(root)
	if err != nil {
		return nil, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		return nil, err
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		return nil, err
	}

	checker := &Checker{
		cfg: cfg, db: database, byCP: vdb.ByCP(installed), ebuilds: map[string][]candidate{},
		unread: map[string]bool{}, held: map[string]bool{}, installed: installed, Problems: nil, Warnings: nil,
		world: nil, system: nil,
	}

	checker.system, err = cfg.Set(config.SetSystem)
	if err != nil {
		return nil, err
	}

	checker.world, err = cfg.Set(config.SetSelected)
	if err != nil {
		checker.Warnings = append(checker.Warnings, "no world labels: "+err.Error())
	}

	return checker, nil
}

// Installed are the installed packages.
func (c *Checker) Installed() []vdb.Package {
	return c.installed
}

// Config is the configuration the checker reads.
func (c *Checker) Config() *config.Config {
	return c.cfg
}

// Check tells what emerge would do with the targets: atoms, such as "dev-lang/python:3.13", and sets, such as
// "@world". Without targets it checks every installed package. With deep it also checks the installed packages
// that the dependencies of the targets reach, as emerge --deep does.
func (c *Checker) Check(ctx context.Context, args []string, deep bool) ([]Result, error) {
	return c.CheckWithOptions(ctx, args, Options{
		Deep: deep, WithBdeps: true, IgnoreBuiltSlotOperatorDeps: false, IncludeReverseRebuilds: false, DynamicDeps: "",
		recorded: false,
	})
}

// Options controls traversal of installed dependencies and detection of slot-operator rebuilds.
type Options struct {
	// DynamicDeps is the --dynamic-deps of emerge, y or n; empty, it is that of EMERGE_DEFAULT_OPTS.
	DynamicDeps                 string
	Deep                        bool
	WithBdeps                   bool
	IgnoreBuiltSlotOperatorDeps bool
	// IncludeReverseRebuilds adds direct consumers; installation callers keep their explicit target list.
	IncludeReverseRebuilds bool
	// recorded follows only what the packages recorded when they were installed, and reads no ebuild.
	recorded bool
}

// CheckWithOptions is Check with explicit emerge dependency options.
func (c *Checker) CheckWithOptions(ctx context.Context, args []string, opts Options) ([]Result, error) {
	targets, err := c.targets(args)
	if err != nil {
		return nil, err
	}

	if opts.Deep {
		targets = c.addDependencies(ctx, targets, opts)
	}

	c.readEbuilds(ctx, targets)

	results := []Result{}
	done := map[string]bool{}

	for _, item := range targets {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("check: %w", err)
		}

		for _, result := range c.checkTarget(item) {
			slot := result.SlotAtom()
			key := slot + " " + result.Status.String()

			// A dependency does not change what emerge does with a slot that a target holds.
			if !done[key] && (!item.deep || !done[slot]) {
				result.Unread = c.unread[result.CP]
				done[key], done[slot] = true, true

				results = append(results, c.label(result))
			}
		}
	}

	results, err = c.checkRebuilds(ctx, results, opts)
	if err != nil {
		return nil, err
	}

	slices.SortFunc(results, func(a, b Result) int {
		return cmp.Or(strings.Compare(a.CP, b.CP), strings.Compare(a.Slot, b.Slot))
	})

	return results, nil
}

func (c *Checker) targets(args []string) ([]target, error) {
	if len(args) == 0 {
		targets := make([]target, 0, len(c.installed))
		for position := range c.installed {
			targets = append(targets, target{dep: nil, installed: &c.installed[position], deep: false, greedy: false})
		}

		return targets, nil
	}

	var targets []target

	for _, arg := range args {
		deps, err := c.resolveArg(arg)
		if err != nil {
			return nil, err
		}

		greedy := !strings.HasPrefix(arg, "@")

		for position := range deps {
			if c.cfg.Provided(deps[position]) {
				c.Warnings = append(c.Warnings, deps[position].String()+" is not checked: package.provided lists it")

				continue
			}

			targets = append(targets, target{dep: &deps[position], installed: nil, deep: false, greedy: greedy})
		}
	}

	return targets, nil
}

// resolveArg turns an argument into atoms: a set, an atom, or a package name whose category the installed
// packages tell.
func (c *Checker) resolveArg(arg string) ([]atom.Dep, error) {
	if name, isSet := strings.CutPrefix(arg, "@"); isSet {
		deps, err := c.cfg.Set(name)
		if err != nil {
			return nil, fmt.Errorf("@%s: %w", name, err)
		}

		return deps, nil
	}

	nameVersion, _, _ := strings.Cut(arg, ":")
	if !strings.Contains(nameVersion, "/") {
		full, err := c.qualify(arg)
		if err != nil {
			return nil, err
		}

		arg = full
	}

	dep, err := atom.ParseDep(arg, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return nil, fmt.Errorf("argument: %w", err)
	}

	return []atom.Dep{dep}, nil
}

// qualify adds the category to a package name, as emerge does, from the installed packages: one whose name is the
// whole name of the atom, so "python-exec" is not a version of "python".
func (c *Checker) qualify(arg string) (string, error) {
	prefix, name := "", arg

	for _, operator := range []string{">=", "<=", "=", "~", ">", "<"} {
		if rest, found := strings.CutPrefix(arg, operator); found {
			prefix, name = operator, rest

			break
		}
	}

	var categories []string

	for installed := range c.byCP {
		category, pkgName, _ := strings.Cut(installed, "/")
		if !strings.HasPrefix(name, pkgName) {
			continue
		}

		dep, err := atom.ParseDep(prefix+category+"/"+name, atom.DepOptions{Wildcards: false, Blockers: false})
		if err == nil && dep.Name == pkgName {
			categories = append(categories, installed)
		}
	}

	slices.Sort(categories)
	categories = slices.Compact(categories)

	switch len(categories) {
	case 1:
		category, _, _ := strings.Cut(categories[0], "/")

		return prefix + category + "/" + name, nil
	case 0:
		return "", fmt.Errorf("%w %q among the installed packages: give its category", ErrNoMatch, arg)
	default:
		return "", fmt.Errorf("%w: %q is ambiguous: %s", ErrNoMatch, arg, strings.Join(categories, ", "))
	}
}

// checkTarget checks the installed slots that a target matches, and for an atom without a slot the newest slot.
func (c *Checker) checkTarget(item target) []Result {
	if item.installed != nil {
		return c.checkInstalled(item)
	}

	dep := *item.dep

	matched := c.installedMatches(dep)
	if len(matched) == 0 {
		result := c.unmatched(dep)
		result.Deep = item.deep

		// emerge leaves a dependency of an installed package broken when it can install nothing for it.
		if item.deep && result.Status == StatusUnavailable {
			return nil
		}

		return []Result{result}
	}

	var added []Result
	if dep.Slot == "" {
		added = c.newSlot(dep.CP(), &dep)
	}

	// emerge satisfies an atom of a set with one package, as one of a dependency: the new slot that it installs, or
	// else the installed version it chooses. It leaves alone the other slots kept installed, such as an older
	// compiler.
	if !item.greedy {
		if len(added) > 0 {
			return added
		}

		matched = c.chosen(matched, &dep)
	}

	results := make([]Result, 0, len(matched)+len(added))
	for _, pkg := range matched {
		results = append(results, c.checkSlot(pkg, &dep, item.deep))
	}

	return append(results, added...)
}

// checkInstalled checks an installed package, and the newer slot that emerge installs along with it, or, for the
// dependency of an atom without a slot, in its place.
func (c *Checker) checkInstalled(item target) []Result {
	if item.deep && item.dep == nil {
		return []Result{c.checkSlot(*item.installed, nil, true)}
	}

	added := c.newSlot(item.installed.CPV.CP(), item.dep)
	if !item.deep {
		return append([]Result{c.checkSlot(*item.installed, nil, false)}, added...)
	}

	if len(added) == 0 {
		return []Result{c.checkSlot(*item.installed, nil, true)}
	}

	added[0].Deep = true

	return added
}

func (c *Checker) checkSlot(pkg vdb.Package, dep *atom.Dep, deep bool) Result {
	result := newResult(pkg.CPV.CP(), pkg.Slot.Main)
	result.Installed, result.Deep = &pkg, deep
	result.InstalledMasks = c.installedMasks(pkg)

	slot := c.candidates(pkg.CPV.CP(), func(ebuild repo.Ebuild) bool { return ebuild.Slot.Main == pkg.Slot.Main })
	inSlot := slices.DeleteFunc(slices.Clone(slot), func(item candidate) bool {
		return dep != nil && !dep.Matches(item.ebuild.Match())
	})
	best := bestVisible(inSlot)
	result.NoEbuild = len(slot) == 0

	switch {
	case best == nil && len(result.InstalledMasks) > 0:
		result.Status = StatusUnavailable
	case best == nil:
		result.Status = StatusCurrent
	case best.CPV.Compare(pkg.CPV) > 0:
		result.Status, result.Best = StatusUpdate, best
	case best.CPV.Compare(pkg.CPV) < 0 && (len(result.InstalledMasks) > 0 || c.ownEbuildHidden(pkg)):
		result.Status, result.Best = StatusDowngrade, best
	default:
		result.Status, result.Best = StatusCurrent, best
	}

	result.Hidden = hiddenAbove(inSlot, pkg.CPV, best)

	return result
}

// newSlot reports the best visible version of a package when it is in a slot that is not installed and newer
// than every installed version, as emerge --update installs it for an atom without a slot. The slot may hold a version
// that the atom leaves out, which the new one then replaces.
func (c *Checker) newSlot(name string, dep *atom.Dep) []Result {
	best := bestVisible(c.candidates(name, func(ebuild repo.Ebuild) bool {
		return dep == nil || dep.Matches(ebuild.Match())
	}))
	if best == nil {
		return nil
	}

	replaces := false

	for _, pkg := range c.byCP[name] {
		// A version that the atom leaves out does not satisfy it, whatever its slot.
		if dep != nil && !dep.Matches(pkg.Match()) {
			replaces = replaces || pkg.Slot.Main == best.Slot.Main

			continue
		}

		// An installed version newer than every visible one stays, unless emerge replaces it.
		if pkg.Slot.Main == best.Slot.Main || (pkg.CPV.Compare(best.CPV) >= 0 && !c.replaceable(pkg)) {
			return nil
		}
	}

	if replaces {
		return []Result{c.unmatched(*dep)}
	}

	result := newResult(name, best.Slot.Main)
	result.Status, result.Best = StatusNewSlot, best

	return []Result{result}
}

// installedMasks tell why emerge would replace an installed version.
func (c *Checker) installedMasks(pkg vdb.Package) []config.Mask {
	return c.cfg.InstalledMasks(pkg.Match(), c.db.Var(pkg, "EAPI"), c.db.Var(pkg, "LICENSE"),
		strings.Fields(c.db.Var(pkg, "USE")))
}

// replaceable reports whether emerge puts a visible ebuild in the place of pkg, an installed version, even an older
// one: pkg is masked, or its own ebuild is gone or masked, as the _equiv_ebuild_visible of Portage tells. An ebuild
// whose metadata could not be read is there.
func (c *Checker) replaceable(pkg vdb.Package) bool {
	return len(c.installedMasks(pkg)) > 0 || c.ownEbuildHidden(pkg)
}

// ownEbuildHidden reports whether the ebuild of pkg itself is missing or masked, and its metadata was readable.
func (c *Checker) ownEbuildHidden(pkg vdb.Package) bool {
	own := bestVisible(c.candidates(pkg.CPV.CP(), func(ebuild repo.Ebuild) bool {
		return ebuild.CPV.Compare(pkg.CPV) == 0
	}))

	return own == nil && !c.unread[pkg.CPV.CP()]
}

// unmatched checks an atom that no installed version matches. The package can be installed all the same, in another
// version or slot, which emerge replaces or adds to.
func (c *Checker) unmatched(dep atom.Dep) Result {
	all := c.candidates(dep.CP(), func(ebuild repo.Ebuild) bool { return dep.Matches(ebuild.Match()) })
	best := bestVisible(all)

	result := newResult(dep.CP(), "")
	result.Status, result.NoEbuild = StatusUnavailable, len(all) == 0

	if best == nil {
		result.Hidden = hiddenAbove(all, atom.CPV{Category: "", Name: "", Version: "0", Revision: ""}, nil)

		return result
	}

	result.Status, result.Best, result.Slot = StatusNew, best, best.Slot.Main

	for _, pkg := range c.byCP[dep.CP()] {
		if pkg.Slot.Main != best.Slot.Main {
			result.Status = StatusNewSlot

			continue
		}

		result.Installed, result.InstalledMasks = &pkg, c.installedMasks(pkg)

		switch order := best.CPV.Compare(pkg.CPV); {
		case order > 0:
			result.Status = StatusUpdate
		case order < 0:
			result.Status = StatusDowngrade
		default:
			result.Status = StatusRebuild
		}

		break
	}

	return result
}

func newResult(cp, slot string) Result {
	return Result{
		Installed: nil, Best: nil, InstalledMasks: nil, Hidden: nil, Labels: nil, RebuildReasons: nil,
		CP: cp, Slot: slot,
		Status: StatusCurrent, Deep: false, NoEbuild: false, Unread: false,
	}
}

// candidates are the ebuilds of a package that keep returns true for, with their masks; the metadata of a package
// is read once.
func (c *Checker) candidates(name string, keep func(repo.Ebuild) bool) []candidate {
	all, read := c.ebuilds[name]
	if !read {
		all = c.store(name, c.ebuildsOf(name))
	}

	var kept []candidate

	for _, item := range all {
		if keep(item.ebuild) {
			kept = append(kept, item)
		}
	}

	return kept
}

// packageEbuilds are the ebuilds of a package with their masks, and the problems found in reading them.
type packageEbuilds struct {
	all      []candidate
	problems []string
	unread   bool
}

// readEbuilds reads the ebuilds of the targets' packages, parallel.Readers at a time. They are stored in
// the order of the targets, which keeps the problems in the order that candidates found them in.
func (c *Checker) readEbuilds(ctx context.Context, targets []target) {
	var names []string

	listed := map[string]bool{}

	for _, item := range targets {
		name := item.cp()

		_, read := c.ebuilds[name]
		if !read && !listed[name] {
			listed[name] = true

			names = append(names, name)
		}
	}

	read := make([]packageEbuilds, len(names))

	parallel.Each(ctx, parallel.Readers, len(names), func(index int) {
		read[index] = c.ebuildsOf(names[index])
	})

	// Check stops at a done context: what is left unread is not stored as without ebuilds.
	if ctx.Err() != nil {
		return
	}

	for index, name := range names {
		c.store(name, read[index])
	}
}

// ebuildsOf reads the ebuilds of a package. It changes nothing, so that readEbuilds reads several packages at once.
func (c *Checker) ebuildsOf(name string) packageEbuilds {
	ebuilds, errs := c.cfg.Repos().Ebuilds(name)
	read := packageEbuilds{all: nil, problems: nil, unread: len(errs) > 0}

	for _, err := range errs {
		read.problems = append(read.problems, err.Error())
	}

	for _, ebuild := range ebuilds {
		if ebuild.Stale {
			read.problems = append(read.problems, ebuild.CPV.String()+"::"+ebuild.Repo.Name+
				": the metadata cache is older than the ebuild")
		}

		read.all = append(read.all, candidate{masks: c.cfg.EbuildMasks(ebuild), ebuild: ebuild})
	}

	return read
}

// store keeps the ebuilds of a package for candidates, and returns them.
func (c *Checker) store(name string, read packageEbuilds) []candidate {
	c.ebuilds[name] = read.all
	c.Problems = append(c.Problems, read.problems...)

	if read.unread {
		c.unread[name] = true
	}

	return read.all
}

// bestVisible is the visible ebuild emerge would choose: the highest version, from the repository with the
// highest priority between equal ones.
func bestVisible(candidates []candidate) *repo.Ebuild {
	var best *repo.Ebuild

	for position := range candidates {
		item := &candidates[position]
		if len(item.masks) > 0 {
			continue
		}

		if best == nil || better(item.ebuild, *best) {
			best = &item.ebuild
		}
	}

	return best
}

// better reports whether a is a higher version than b. Ebuilds come from the repository with the highest
// priority first, so between equal versions the first one stays the best, as in Portage.
func better(a, b repo.Ebuild) bool {
	return a.CPV.Compare(b.CPV) > 0
}

// hiddenAbove are the masked versions newer than both the installed and the chosen one, newest first.
func hiddenAbove(candidates []candidate, installed atom.CPV, best *repo.Ebuild) []Hidden {
	floor := installed
	if best != nil && best.CPV.Compare(floor) > 0 {
		floor = best.CPV
	}

	var hidden []Hidden

	for _, item := range candidates {
		if len(item.masks) > 0 && item.ebuild.CPV.Compare(floor) > 0 {
			hidden = append(hidden, Hidden{Masks: item.masks, Ebuild: item.ebuild})
		}
	}

	slices.SortFunc(hidden, func(a, b Hidden) int { return b.Ebuild.CPV.Compare(a.Ebuild.CPV) })

	return hidden
}

// label names the sets of the targets that hold a result's package, in the installed version or in the one that
// emerge would install.
func (c *Checker) label(result Result) Result {
	var versions []atom.Match

	if result.Installed != nil {
		versions = append(versions, result.Installed.Match())
	}

	if result.Best != nil {
		versions = append(versions, result.Best.Match())
	}

	for _, set := range []struct {
		name string
		deps []atom.Dep
	}{{name: LabelWorld, deps: c.world}, {name: LabelSystem, deps: c.system}} {
		if slices.ContainsFunc(set.deps, func(dep atom.Dep) bool {
			return slices.ContainsFunc(versions, dep.Matches)
		}) {
			result.Labels = append(result.Labels, set.name)
		}
	}

	return result
}

// Installable splits the slots of results into those that emerge can install a version in, as atoms, and warnings
// for the others, which it would refuse, stopping before it builds anything. A package with ebuilds whose metadata
// could not be read stays, as emerge regenerates it: emerge decides.
func Installable(results []Result) ([]string, []string) {
	var targets, warnings []string

	for _, result := range results {
		target := result.SlotAtom()

		switch {
		case result.Best != nil || result.Unread:
			targets = append(targets, target)
		case result.NoEbuild:
			warnings = append(warnings, "Not rebuilt: "+target+", which no repository has any more")
		default:
			warnings = append(warnings, "Not rebuilt: "+target+", which has no version that can be installed")
		}
	}

	return targets, warnings
}

// String is the letter emerge prints for a status, or a word for those it has none for.
func (s Status) String() string {
	switch s {
	case StatusCurrent:
		return "current"
	case StatusUpdate:
		return "U"
	case StatusDowngrade:
		return "UD"
	case StatusNewSlot:
		return "NS"
	case StatusNew:
		return "N"
	case StatusUnavailable:
		return "unavailable"
	case StatusRebuild:
		return "R"
	default:
		return fmt.Sprintf("status(%d)", s)
	}
}

// Pending reports whether emerge would install something for the status.
func (s Status) Pending() bool {
	return s == StatusUpdate || s == StatusDowngrade || s == StatusNewSlot || s == StatusNew || s == StatusRebuild
}
