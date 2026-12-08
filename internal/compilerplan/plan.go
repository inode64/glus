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
	"github.com/inode64/glus/portage/update"
	"github.com/inode64/glus/portage/vdb"
)

// Compiler family names accepted by the selector.
const (
	GCC     = "gcc"
	Clang   = "clang"
	unknown = "unknown"
)

var errSelection = errors.New("invalid compiler rebuild selection")

// Options selects compiler families and optionally limits the installed packages examined.
type Options struct {
	Compilers      string
	Packages       []string
	Exclude        []string
	IncludeUnknown bool
}

// Parse accepts gcc and clang (also spelled llvm), separated by commas or spaces.
func Parse(value string) ([]string, error) {
	var names []string

	for _, name := range strings.FieldsFunc(value, func(char rune) bool { return char == ',' || char == ' ' }) {
		if name == "llvm" {
			name = Clang
		}

		if name != GCC && name != Clang {
			return nil, fmt.Errorf("%w: compiler %q; expected gcc or clang (llvm)", errSelection, name)
		}

		names = append(names, name)
	}

	if len(names) == 0 {
		return nil, fmt.Errorf("%w: --rebuild-compiler requires gcc or clang (llvm)", errSelection)
	}

	slices.Sort(names)

	return slices.Compact(names), nil
}

// Record describes evidence, not proof that every object of a package used the same compiler.
type Record struct {
	Atom        string   `json:"atom"`
	Family      string   `json:"family"`
	Blocked     string   `json:"blocked,omitempty"`
	Compilers   []string `json:"compilers,omitempty"`
	Evidence    []string `json:"evidence,omitempty"`
	Hints       []string `json:"hints,omitempty"`
	Problems    []string `json:"problems,omitempty"`
	NativeFiles int      `json:"native_files"`
	Unknown     bool     `json:"unknown"`
	Selected    bool     `json:"selected"`
}

// Plan keeps every inspected package, including indeterminate and excluded compiler families.
type Plan struct {
	Records  []Record `json:"packages"`
	Problems []string `json:"problems,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// Build inventories the installed packages and checks exact versions against the repositories.
func Build(ctx context.Context, root *fsroot.Root, opts Options) (*Plan, error) {
	families, err := Parse(opts.Compilers)
	if err != nil {
		return nil, err
	}

	checker, err := update.New(ctx, root)
	if err != nil {
		return nil, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		return nil, err
	}

	packages, err := selectPackages(checker, opts.Packages, opts.Exclude)
	if err != nil {
		return nil, err
	}

	plan := &Plan{}
	plan.Warnings = slices.Concat(checker.Config().Warnings, checker.Warnings)

	var targets []string

	for _, pkg := range packages {
		record := inspect(ctx, root, database, pkg)

		record.Selected = opts.IncludeUnknown && record.Unknown || intersects(families, record.Compilers)
		if record.Selected {
			targets = append(targets, record.Atom)
		}

		if record.Selected && strings.HasSuffix(pkg.CPV.Name, "-bin") {
			record.Blocked = "binary recipe (-bin); a source recipe must be chosen separately"
		}

		plan.Problems = append(plan.Problems, record.Problems...)
		plan.Records = append(plan.Records, record)
	}

	err = ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("compiler inventory: %w", err)
	}

	if len(targets) == 0 {
		return plan, nil
	}

	results, err := checker.Check(ctx, targets, false)
	if err != nil {
		return nil, err
	}

	plan.Problems = append(plan.Problems, checker.Problems...)
	plan.checkVersions(results)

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

func selectPackages(checker *update.Checker, words, excludes []string) ([]vdb.Package, error) {
	deps, err := packageAtoms(checker, words)
	if err != nil {
		return nil, err
	}

	packages := checker.Installed()

	if len(words) > 0 {
		var unmatched []int

		packages, unmatched = cli.Select(packages, deps)
		if len(unmatched) > 0 || len(packages) == 0 {
			return nil, fmt.Errorf("%w: requested packages must be installed", errSelection)
		}
	}

	excluded, err := cli.ParseAtoms(excludes)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(slices.Clone(packages), func(pkg vdb.Package) bool {
		for _, dep := range excluded {
			if dep.Matches(pkg.Match()) {
				return true
			}
		}

		return false
	}), nil
}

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

func intersects(one, other []string) bool {
	for _, value := range one {
		if slices.Contains(other, value) {
			return true
		}
	}

	return false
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

func (p *Plan) checkVersions(results []update.Result) {
	byAtom := map[string]update.Result{}

	for _, result := range results {
		if result.Installed != nil {
			byAtom[exact(*result.Installed)] = result
		}
	}

	for index := range p.Records {
		record := &p.Records[index]
		if !record.Selected || record.Blocked != "" {
			continue
		}

		result, found := byAtom[record.Atom]
		switch {
		case !found || result.Best == nil:
			record.Blocked = "installed version has no visible ebuild in its original repository"
		case result.Unread || result.Best.Stale:
			record.Blocked = "repository metadata is missing or stale"
		}
	}
}
