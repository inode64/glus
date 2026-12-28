// Package compilerplan inventories compiler evidence and selects installed versions for source rebuilds.
package compilerplan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/update"
	"github.com/inode64/glus/portage/vdb"
)

// Names accepted by the selector. GCC and Clang select what they compiled, by the evidence of the package; the others
// select what uses them, by its recorded dependencies.
const (
	GCC        = "gcc"
	Clang      = "clang"
	llvmFamily = "llvm"
	goFamily   = "go"
	rustFamily = "rust"
	unknown    = "unknown"
)

var errSelection = errors.New("invalid compiler rebuild selection")

// Options selects compiler families and optionally limits the installed packages examined.
type Options struct {
	Compilers      string
	Packages       []string
	Exclude        []string
	IncludeUnknown bool
	// Deep adds the installed packages that the dependencies of Packages reach, those of the build with WithBdeps.
	Deep, WithBdeps bool
}

// Parse accepts gcc, clang, llvm, go and rust, separated by commas or spaces.
func Parse(value string) ([]string, error) {
	const expected = "gcc, clang, llvm, go or rust"

	var names []string

	for _, name := range strings.FieldsFunc(value, func(char rune) bool { return char == ',' || char == ' ' }) {
		if !slices.Contains([]string{GCC, Clang, llvmFamily, goFamily, rustFamily}, name) {
			return nil, fmt.Errorf("%w: compiler %q; expected %s", errSelection, name, expected)
		}

		names = append(names, name)
	}

	if len(names) == 0 {
		return nil, fmt.Errorf("%w: --rebuild-compiler requires %s", errSelection, expected)
	}

	slices.Sort(names)

	return slices.Compact(names), nil
}

// Record describes evidence, not proof that every object of a package used the same compiler.
type Record struct {
	Atom    string `json:"atom"`
	Family  string `json:"family"`
	Blocked string `json:"blocked,omitempty"`
	// BuildTime is what the text tells before the atom of how long building the package takes, or empty.
	BuildTime string `json:"-"`
	// recipe is the language that the recipe builds, Go or Rust, or empty.
	recipe    string
	Compilers []string `json:"compilers,omitempty"`
	// Uses are Go, Rust and LLVM when the recorded dependencies tell that the package uses them.
	Uses        []string `json:"uses,omitempty"`
	Evidence    []string `json:"evidence,omitempty"`
	Hints       []string `json:"hints,omitempty"`
	Problems    []string `json:"problems,omitempty"`
	NativeFiles int      `json:"native_files"`
	// MissingFiles counts the recorded files that are no longer on the system, or whose filesystem is not mounted.
	MissingFiles int `json:"missing_files,omitempty"`
	// PrebuiltFiles counts the files that the ebuild declares prebuilt, whose compiler is not of this system.
	PrebuiltFiles int `json:"prebuilt_files,omitempty"`
	// goFiles and rustFiles are the native files of Go and of Rust.
	goFiles, rustFiles int
	Unknown            bool `json:"unknown"`
	Selected           bool `json:"selected"`
}

// Plan keeps every inspected package, including indeterminate and excluded compiler families.
type Plan struct {
	Records  []Record `json:"packages"`
	Problems []string `json:"problems,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// Excludes are the atoms that make emerge leave alone the packages that Options.Exclude leaves out.
	Excludes []string `json:"-"`
}

// Build inventories the installed packages and checks exact versions against the repositories.
func Build(ctx context.Context, root *fsroot.Root, opts Options) (*Plan, error) {
	families, err := Parse(opts.Compilers)
	if err != nil {
		return nil, err
	}

	if opts.IncludeUnknown && !slices.ContainsFunc(families, compiles) {
		return nil, fmt.Errorf("%w: --include-unknown is about the compiler of C, and requires gcc or clang",
			errSelection)
	}

	checker, err := update.New(ctx, root)
	if err != nil {
		return nil, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		return nil, err
	}

	packages, err := selectPackages(checker, opts)
	if err != nil {
		return nil, err
	}

	packages, excludes, err := exclude(checker, packages, opts.Exclude)
	if err != nil {
		return nil, err
	}

	plan := &Plan{
		Records: make([]Record, 0, len(packages)), Problems: slices.Clone(checker.Problems),
		Warnings: slices.Concat(checker.Config().Warnings, checker.Warnings), Excludes: excludes,
	}

	for _, pkg := range packages {
		record := inspect(ctx, root, database, pkg)

		record.Selected = opts.IncludeUnknown && record.Unknown || slices.ContainsFunc(families, record.isOf)
		if record.Selected && binaryRecipe(pkg) {
			record.Blocked = "binary recipe (-bin); a source recipe must be chosen separately"
		}

		plan.Problems = append(plan.Problems, record.Problems...)
		plan.Records = append(plan.Records, record)
	}

	err = ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("compiler inventory: %w", err)
	}

	err = plan.checkVersions(ctx, checker.Config())
	if err != nil {
		return nil, err
	}

	return plan, nil
}

func packageAtoms(checker *update.Checker, words []string) ([]atom.Dep, error) {
	var deps []atom.Dep

	for _, word := range words {
		var (
			parsed []atom.Dep
			err    error
		)
		if after, ok := strings.CutPrefix(word, "@"); ok {
			parsed, err = checker.Config().Set(after)
		} else {
			parsed, err = cli.ParseAtoms([]string{word})
		}

		if err != nil {
			return nil, err
		}

		deps = append(deps, parsed...)
	}

	return deps, nil
}

func selectPackages(checker *update.Checker, opts Options) ([]vdb.Package, error) {
	deps, err := packageAtoms(checker, opts.Packages)
	if err != nil {
		return nil, err
	}

	packages := checker.Installed()

	if len(opts.Packages) > 0 {
		var unmatched []int

		packages, unmatched = cli.Select(packages, deps)
		if len(unmatched) > 0 || len(packages) == 0 {
			return nil, fmt.Errorf("%w: requested packages must be installed", errSelection)
		}

		if opts.Deep {
			packages = checker.WithDependencies(packages, opts.WithBdeps)
		}
	}

	return packages, nil
}

// exclude leaves out of packages those that words match, atoms or sets, and returns the atoms that make emerge leave
// them alone too. Its --exclude refuses the whole command over anything but names and slots: a set, a version or a
// repository is told as the slots of the installed packages that it matches.
func exclude(checker *update.Checker, packages []vdb.Package, words []string) ([]vdb.Package, []string, error) {
	var (
		excluded []atom.Dep
		names    []string
	)

	for _, word := range words {
		deps, err := packageAtoms(checker, []string{word})
		if err != nil {
			return nil, nil, err
		}

		excluded = append(excluded, deps...)

		if len(deps) == 1 && deps[0].Op == atom.OpNone && deps[0].Repo == "" && !strings.HasPrefix(word, "@") {
			names = append(names, word)

			continue
		}

		matched, _ := cli.Select(checker.Installed(), deps)
		for _, pkg := range matched {
			names = append(names, slotAtom(pkg))
		}
	}

	return slices.DeleteFunc(slices.Clone(packages), func(pkg vdb.Package) bool {
		return slices.ContainsFunc(excluded, func(dep atom.Dep) bool { return dep.Matches(pkg.Match()) })
	}), names, nil
}

// slotAtom names the slot of pkg, without its version.
func slotAtom(pkg vdb.Package) string {
	if pkg.Slot.Main == "" {
		return pkg.CPV.CP()
	}

	return pkg.CPV.CP() + ":" + pkg.Slot.Main
}

// binaryRecipe tells whether the name of pkg says that it installs prebuilt files.
func binaryRecipe(pkg vdb.Package) bool { return strings.HasSuffix(pkg.CPV.Name, "-bin") }

func exact(pkg vdb.Package) string {
	value := "=" + pkg.CPV.String()
	if pkg.Slot.Main != "" {
		value += ":" + pkg.Slot.Main
	}

	if pkg.Repo != "" {
		value += "::" + pkg.Repo
	}

	return value
}

// Targets returns exact atoms; an incomplete or blocked plan must never execute partially.
func (p *Plan) Targets() ([]string, error) {
	var targets []string

	if len(p.Problems) > 0 {
		return nil, fmt.Errorf("%w: incomplete inventory or repository metadata", errSelection)
	}

	for _, record := range p.Records {
		if !record.Selected {
			continue
		}

		if record.Blocked != "" {
			return nil, fmt.Errorf("%w: %s: %s", errSelection, record.Atom, record.Blocked)
		}

		targets = append(targets, record.Atom)
	}

	return targets, nil
}

func (p *Plan) checkVersions(ctx context.Context, cfg *config.Config) error {
	for index := range p.Records {
		err := ctx.Err()
		if err != nil {
			return fmt.Errorf("check compiler rebuild: %w", err)
		}

		record := &p.Records[index]
		if !record.Selected || record.Blocked != "" {
			continue
		}

		for _, problem := range record.checkVersion(cfg) {
			p.Problems = append(p.Problems, problem.Error())
		}
	}

	return nil
}

func (r *Record) checkVersion(cfg *config.Config) []error {
	dep, err := atom.ParseDep(r.Atom, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return []error{err}
	}

	ebuilds, problems := cfg.Repos().MatchingEbuilds(dep)
	r.Blocked = "installed version has no visible ebuild in its original repository"

	for _, ebuild := range ebuilds {
		if len(cfg.EbuildMasks(ebuild)) > 0 {
			continue
		}

		r.Blocked = ""
		if len(problems) > 0 || ebuild.Stale {
			r.Blocked = "repository metadata is missing or stale"
		}

		break
	}

	return problems
}
