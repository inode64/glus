package querycmd

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// Claims of an owner in the JSON answer of belongs.
const (
	claimEntry  = "entry"
	claimTarget = "target"
	claimParent = "parent"
)

type pathsReport struct {
	Paths []pathReport `json:"paths"`
}

type pathReport struct {
	Path   string        `json:"path"`
	Owners []ownerReport `json:"owners"`
}

type ownerReport struct {
	packageReport

	// Claim is how the package records the path: through the entry for it, as the target of a link, or as a
	// directory above an entry.
	Claim string      `json:"claim"`
	Entry entryReport `json:"entry"`
}

type filesReport struct {
	Packages []packageFiles `json:"packages"`
}

type packageFiles struct {
	packageReport

	Files []entryReport `json:"files"`
}

type usesReport struct {
	Packages []packageUses `json:"packages"`
}

type packageUses struct {
	packageReport

	Flags []flagReport `json:"flags"`
}

type flagReport struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

func (o *output) listJSON[P interface{ Neutral() pkgdb.Package }](packages []P) {
	reports := make([]packageReport, 0, len(packages))
	for _, pkg := range packages {
		reports = append(reports, reportPackage(pkg.Neutral()))
	}

	o.json(map[string][]packageReport{"packages": reports})
}

func (o *output) list(packages []vdb.Package, asJSON bool) {
	if asJSON {
		o.listJSON(packages)

		return
	}

	for _, pkg := range packages {
		line := pkg.CPV.String()
		if slot := pkg.Slot.String(); slot != "" {
			line += ":" + slot
		}

		if pkg.Repo != "" {
			line += "::" + pkg.Repo
		}

		o.line(line)
	}
}

// belongs tells the packages that record each path. It reads every CONTENTS once for all the paths.
func (o *output) belongs(ctx context.Context, root *fsroot.Root, source pkgdb.Source, opts *options) {
	names := make([]string, len(opts.args))
	targets := make([]string, len(opts.args))

	for index, name := range opts.args {
		names[index] = fsroot.Clean(name)
		targets[index] = pkgdb.Canonical(root, name)
	}

	owners, unread, err := pkgdb.FindOwnersOf(ctx, source, targets)
	if err != nil {
		o.problem(err.Error(), cli.ExitIncomplete)

		return
	}

	report := pathsReport{Paths: make([]pathReport, 0, len(names))}

	for index, name := range names {
		if len(owners[index]) == 0 {
			o.problem(cli.Quote(name)+": recorded by no package", cli.ExitFound)
		}

		if opts.asJSON {
			report.Paths = append(report.Paths, reportPath(name, owners[index]))

			continue
		}

		for _, owner := range owners[index] {
			line := owner.Package.String() + ": " + cli.Quote(name)
			if owner.Flags&(pkgdb.FlagParent|pkgdb.FlagTarget) != 0 || fsroot.Clean(owner.Entry.Path) != name {
				line += " (" + cli.Claim(owner) + ")"
			}

			o.line(line)
		}
	}

	for _, pkg := range unread {
		o.unread(pkg.Package.String(), pkg.Lines)
	}

	if opts.asJSON {
		o.json(report)
	}
}

func reportPath(name string, owners []pkgdb.Ownership) pathReport {
	report := pathReport{Path: name, Owners: make([]ownerReport, 0, len(owners))}

	for _, owner := range owners {
		claim := claimEntry

		switch {
		case owner.Flags&pkgdb.FlagParent != 0:
			claim = claimParent
		case owner.Flags&pkgdb.FlagTarget != 0:
			claim = claimTarget
		}

		report.Owners = append(report.Owners, ownerReport{
			packageReport: reportPackage(owner.Package), Claim: claim, Entry: reportEntry(owner.Entry),
		})
	}

	return report
}

// files tells the paths that each package recorded, of the kinds asked for, sorted as equery files sorts them.
func (o *output) files(ctx context.Context, source pkgdb.Source, packages []pkgdb.Package, opts *options) {
	report := filesReport{Packages: make([]packageFiles, 0, len(packages))}
	several := len(packages) > 1

	for _, pkg := range packages {
		err := ctx.Err()
		if err != nil {
			o.problem(fmt.Errorf("list files: %w", err).Error(), cli.ExitIncomplete)

			return
		}

		entries, ok := o.entries(source, pkg, opts.kinds)
		if !ok {
			continue
		}

		if opts.asJSON {
			files := packageFiles{
				packageReport: reportPackage(pkg),
				Files:         make([]entryReport, 0, len(entries)),
			}
			for _, entry := range entries {
				files.Files = append(files.Files, reportEntry(entry))
			}

			report.Packages = append(report.Packages, files)

			continue
		}

		for _, entry := range entries {
			o.line(prefix(pkg.ID, several) + describeEntry(entry))
		}
	}

	if opts.asJSON {
		o.json(report)
	}
}

// entries are the CONTENTS entries of pkg of the kinds asked for, sorted by path; not ok when CONTENTS could not
// be read. The malformed lines are told and skipped.
func (o *output) entries(source pkgdb.Source, pkg pkgdb.Package, kinds map[pkgdb.EntryType]bool) ([]pkgdb.Entry,
	bool,
) {
	entries := make([]pkgdb.Entry, 0)

	skipped, err := source.Contents(pkg, func(entry pkgdb.Entry) error {
		if kinds == nil || kinds[entry.Type] {
			entries = append(entries, entry)
		}

		return nil
	})
	if err != nil {
		o.problem(err.Error(), cli.ExitIncomplete)

		return nil, false
	}

	if skipped > 0 {
		o.unread(pkg.ID, skipped)
	}

	// CONTENTS lists the paths in the order of the merge; sorted, those of a directory come together.
	slices.SortStableFunc(entries, func(a, b pkgdb.Entry) int { return cmp.Compare(a.Path, b.Path) })

	return entries, true
}

// describeEntry is the path of entry, with the target of a link after " -> ", as equery files writes them.
func describeEntry(entry pkgdb.Entry) string {
	if entry.Type == pkgdb.Sym {
		return cli.Quote(entry.Path) + " -> " + cli.Quote(entry.Target)
	}

	return cli.Quote(entry.Path)
}

// uses tells the USE flags that the ebuild of each package declares, and which of them it was built with.
func (o *output) uses(ctx context.Context, database *vdb.DB, packages []vdb.Package, asJSON bool) {
	report := usesReport{Packages: make([]packageUses, 0, len(packages))}
	several := len(packages) > 1

	for _, pkg := range packages {
		err := ctx.Err()
		if err != nil {
			o.problem(fmt.Errorf("read USE flags: %w", err).Error(), cli.ExitIncomplete)

			return
		}

		flags := useFlags(database, pkg)

		if asJSON {
			report.Packages = append(
				report.Packages,
				packageUses{packageReport: reportPackage(pkg.Neutral()), Flags: flags},
			)

			continue
		}

		for _, flag := range flags {
			sign := "-"
			if flag.Enabled {
				sign = "+"
			}

			o.line(prefix(pkg.CPV.String(), several) + sign + flag.Name)
		}
	}

	if asJSON {
		o.json(report)
	}
}

// useFlags are the flags of IUSE that pkg declares, and whether it was built with each one.
func useFlags(database *vdb.DB, pkg vdb.Package) []flagReport {
	flags := database.Flags(pkg)
	reports := make([]flagReport, 0, len(flags))

	for _, flag := range flags {
		reports = append(reports, flagReport(flag))
	}

	return reports
}
