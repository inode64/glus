package querycmd

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

type dependsReport struct {
	Dependents []dependentReport `json:"dependents"`
}

type dependentReport struct {
	packageReport

	Dependencies []dependencyReport `json:"dependencies"`
}

// dependencyReport is an atom of a dependency variable that names some of the packages asked about.
type dependencyReport struct {
	Atom     string `json:"atom"`
	Variable string `json:"variable"`
	// Matches are the packages asked about that the atom names.
	Matches []string `json:"matches"`
	// AnyOf tells that the atom is a member of a "|| ( )" group, which another member can satisfy.
	AnyOf bool `json:"any_of"`
}

// depends tells the installed packages whose recorded dependencies name the packages asked about. Of the atoms of
// opts, those at unmatched match no installed package, which was told.
func (o *output) depends(
	ctx context.Context, database *vdb.DB, installed, targets []vdb.Package, opts *options, unmatched []int,
) {
	byCP := vdb.ByCP(targets)

	// needed tells, for each atom of opts, whether a package depends on one of those it matches.
	needed := make([]bool, len(opts.deps))
	report := dependsReport{Dependents: make([]dependentReport, 0)}

	for _, pkg := range installed {
		err := ctx.Err()
		if err != nil {
			o.problem(fmt.Errorf("find dependencies: %w", err).Error(), cli.ExitIncomplete)

			return
		}

		found := o.dependenciesOn(database, pkg, byCP)
		if len(found) == 0 {
			continue
		}

		markNeeded(needed, opts.deps, targets, found)
		o.dependent(&report, opts.asJSON, pkg.Neutral(), found, " in || ( )")
	}

	for index, isNeeded := range needed {
		if !isNeeded && !slices.Contains(unmatched, index) {
			o.problem("no installed package depends on "+opts.args[index], cli.ExitFound)
		}
	}

	if opts.asJSON {
		o.json(report)
	}
}

// dependent adds pkg and the dependencies found of it to report with asJSON, or else tells them, with among after
// those that are alternatives.
func (o *output) dependent(
	report *dependsReport, asJSON bool, pkg pkgdb.Package, found []dependencyReport, among string,
) {
	if asJSON {
		report.Dependents = append(report.Dependents, dependentReport{
			packageReport: reportPackage(pkg), Dependencies: found,
		})

		return
	}

	for _, line := range describeDependencies(found, among) {
		o.line(pkg.String() + ": " + line)
	}
}

// dependenciesOn are the atoms of the recorded dependencies of pkg that name some of the packages of byCP. A
// sub-slot does not count: the one that Portage records for the := operator is the sub-slot that pkg was built
// against, and pkg still depends on the package when a newer sub-slot replaced it.
func (o *output) dependenciesOn(
	database *vdb.DB, pkg vdb.Package, byCP map[string][]vdb.Package,
) []dependencyReport {
	var found []dependencyReport

	problem := func(key string, err error) {
		o.problem(pkg.CPV.String()+": "+key+": "+err.Error(), cli.ExitIncomplete)
	}

	for key, tree := range database.Dependencies(pkg, problem) {
		eachAtom(tree, false, func(text string, anyOf bool) {
			matches := named(text, byCP)
			if len(matches) > 0 {
				found = append(found, dependencyReport{Atom: text, Variable: key, Matches: matches, AnyOf: anyOf})
			}
		})
	}

	return found
}

// named are the packages of byCP that the atom of a dependency names, whatever their sub-slot.
func named(text string, byCP map[string][]vdb.Package) []string {
	// A malformed atom names nothing, and a blocker keeps a package out instead of needing it.
	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
	if err != nil || dep.Blocker {
		return nil
	}

	dep.SubSlot = ""

	var matches []string

	for _, target := range byCP[dep.CP()] {
		if dep.Matches(target.Match()) {
			matches = append(matches, target.CPV.String())
		}
	}

	return matches
}

// eachAtom calls visit for each leaf of node, with whether a "|| ( )" group holds it.
func eachAtom(node atom.Node, anyOf bool, visit func(text string, anyOf bool)) {
	if node.Leaf != "" {
		visit(node.Leaf, anyOf)

		return
	}

	for _, child := range node.Children {
		eachAtom(child, anyOf || node.AnyOf, visit)
	}
}

// markNeeded sets needed for the atoms that match a package that found names.
func markNeeded(needed []bool, deps []atom.Dep, targets []vdb.Package, found []dependencyReport) {
	for _, target := range targets {
		named := slices.ContainsFunc(found, func(dependency dependencyReport) bool {
			return slices.Contains(dependency.Matches, target.CPV.String())
		})
		if !named {
			continue
		}

		for index, dep := range deps {
			if dep.Matches(target.Match()) {
				needed[index] = true
			}
		}
	}
}

// describeDependencies are the lines of the dependencies of a package: each atom once, with the variables that
// hold it, marked with anyOf when it has alternatives, as in a "|| ( )" group.
func describeDependencies(found []dependencyReport, anyOf string) []string {
	var (
		atoms     []string
		variables = map[string][]string{}
	)

	for _, dependency := range found {
		if _, seen := variables[dependency.Atom]; !seen {
			atoms = append(atoms, dependency.Atom)
		}

		variable := dependency.Variable
		if dependency.AnyOf {
			variable += anyOf
		}

		if !slices.Contains(variables[dependency.Atom], variable) {
			variables[dependency.Atom] = append(variables[dependency.Atom], variable)
		}
	}

	lines := make([]string, 0, len(atoms))
	for _, text := range atoms {
		lines = append(lines, text+" ("+strings.Join(variables[text], ", ")+")")
	}

	return lines
}
