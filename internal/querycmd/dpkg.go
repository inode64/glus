package querycmd

import (
	"context"
	"slices"
	"strings"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
)

// kib is the unit of the Installed-Size of a package.
const kib = 1 << 10

// runDpkg answers the question of opts from the database of dpkg, on Debian and Ubuntu.
func (o *output) runDpkg(ctx context.Context, root *fsroot.Root, opts *options) {
	database, err := dpkg.Open(root)
	if err != nil {
		o.problem(err.Error(), cli.ExitUsage)

		return
	}

	source := database.Source()

	if opts.question == belongsQuestion {
		o.belongs(ctx, root, source, opts)

		return
	}

	records, err := database.Packages(ctx)
	if err == nil {
		// The source finds the contents of the packages that it read.
		_, err = source.Packages(ctx)
	}

	if err != nil {
		o.problem(err.Error(), cli.ExitIncomplete)

		return
	}

	chosen, unmatched, err := dpkg.Select(records, opts.args)
	if err != nil {
		o.problem(err.Error(), cli.ExitUsage)

		return
	}

	for _, index := range unmatched {
		o.problem(errNoMatch.Error()+" "+opts.args[index], cli.ExitFound)
	}

	switch opts.question {
	case listQuestion:
		o.listDpkg(chosen, opts.asJSON)
	case sizeQuestion:
		o.writeSizes(measureAll(ctx, o, chosen, func(pkg dpkg.Package) (packageSize, bool) {
			return o.sizeDpkg(root, source, pkg)
		}), opts.asJSON)
	case dependsQuestion:
		o.dependsDpkg(records, chosen, opts, unmatched)
	default:
		neutral := make([]pkgdb.Package, 0, len(chosen))
		for _, pkg := range chosen {
			neutral = append(neutral, pkg.Neutral())
		}

		o.files(ctx, source, neutral, opts)
	}
}

// sizeDpkg measures pkg: the Installed-Size that it records, and how many files it installed; not ok when its
// list of paths could not be read.
func (o *output) sizeDpkg(root *fsroot.Root, source pkgdb.Source, pkg dpkg.Package) (packageSize, bool) {
	entries, read := o.entries(source, pkg.Neutral(), objects())

	// A removed package takes only the configuration files that it left, not its Installed-Size.
	size := pkg.InstalledSize * kib
	if pkg.State == dpkg.ConfigFiles {
		size = onDisk(root, entries)
	}

	return packageSize{packageReport: reportPackage(pkg.Neutral()), Size: size, Files: len(entries)}, read
}

// listDpkg writes a line for each package, as apt names it, with its state when dpkg left it unfinished or removed
// it but for its configuration files.
func (o *output) listDpkg(packages []dpkg.Package, asJSON bool) {
	reports := make([]packageReport, 0, len(packages))

	for _, pkg := range packages {
		if asJSON {
			reports = append(reports, reportPackage(pkg.Neutral()))

			continue
		}

		line := pkg.ID()
		if pkg.State != dpkg.Installed {
			line += " (" + pkg.State + ")"
		}

		o.line(line)
	}

	if asJSON {
		o.json(map[string][]packageReport{"packages": reports})
	}
}

// dependsDpkg tells the installed packages whose Depends or Pre-Depends name the packages of targets, whatever
// their architecture; not those that depend on a virtual package that a target provides. Of the names of opts,
// those at unmatched choose no package, which was told.
func (o *output) dependsDpkg(records, targets []dpkg.Package, opts *options, unmatched []int) {
	ids := map[string][]string{}
	for _, target := range targets {
		ids[target.Name] = append(ids[target.Name], target.ID())
	}

	needed := map[string]bool{}
	report := dependsReport{Dependents: make([]dependentReport, 0)}

	for _, pkg := range records {
		if !pkg.Present() || pkg.State == dpkg.ConfigFiles {
			continue
		}

		found := dpkgDependencies(pkg, ids)
		if len(found) == 0 {
			continue
		}

		for _, dependency := range found {
			needed[dependencyName(dependency.Atom)] = true
		}

		if opts.asJSON {
			report.Dependents = append(report.Dependents, dependentReport{
				packageReport: reportPackage(pkg.Neutral()), Dependencies: found,
			})

			continue
		}

		for _, line := range describeDependencies(found, ", among alternatives") {
			o.line(pkg.ID() + ": " + line)
		}
	}

	o.unneeded(targets, needed, opts, unmatched)

	if opts.asJSON {
		o.json(report)
	}
}

// unneeded tells the names of opts that choose packages, none of which another package depends on: those whose
// names needed lacks.
func (o *output) unneeded(targets []dpkg.Package, needed map[string]bool, opts *options, unmatched []int) {
	used := slices.DeleteFunc(slices.Clone(targets), func(pkg dpkg.Package) bool { return !needed[pkg.Name] })

	_, unused, err := dpkg.Select(used, opts.args)
	if err != nil {
		o.problem(err.Error(), cli.ExitUsage)

		return
	}

	for _, index := range unused {
		if !slices.Contains(unmatched, index) {
			o.problem("no installed package depends on "+opts.args[index], cli.ExitFound)
		}
	}
}

// dpkgDependencies are the dependencies of pkg on the packages that ids name, each with the alternatives that
// another package may take its place among.
func dpkgDependencies(pkg dpkg.Package, ids map[string][]string) []dependencyReport {
	var found []dependencyReport

	for _, field := range [][2]string{{"Pre-Depends", pkg.PreDepends}, {"Depends", pkg.Depends}} {
		for clause := range strings.SplitSeq(field[1], ",") {
			alternatives := strings.Split(clause, "|")

			for _, alternative := range alternatives {
				text := strings.TrimSpace(alternative)
				if matches := ids[dependencyName(text)]; len(matches) > 0 {
					found = append(found, dependencyReport{
						Atom: text, Variable: field[0], Matches: matches, AnyOf: len(alternatives) > 1,
					})
				}
			}
		}
	}

	return found
}

// dependencyName is the package that a dependency names, without its version or architecture qualifier:
// libc6 for "libc6:any (>= 2.34)".
func dependencyName(text string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	name, _, _ = strings.Cut(name, "(")
	name, _, _ = strings.Cut(name, ":")

	return name
}
