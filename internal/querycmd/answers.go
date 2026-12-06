package querycmd

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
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

// belongs tells the packages that record each path. It reads every CONTENTS once for all the paths.
func (o *output) belongs(ctx context.Context, root *fsroot.Root, database *vdb.DB, opts *options) {
	names := make([]string, len(opts.args))
	targets := make([]string, len(opts.args))

	for index, name := range opts.args {
		names[index] = fsroot.Clean(name)
		targets[index] = vdb.Canonical(root, name)
	}

	owners, unread, err := vdb.FindOwnersOf(ctx, database, targets)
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
			line := owner.Package.CPV.String() + ": " + cli.Quote(name)
			if owner.Flags&(vdb.FlagParent|vdb.FlagTarget) != 0 || fsroot.Clean(owner.Entry.Path) != name {
				line += " (" + cli.Claim(owner) + ")"
			}

			o.line(line)
		}
	}

	for _, pkg := range unread {
		o.problem(pkg.Package.CPV.String()+": "+cli.Plural(pkg.Lines, "line", "lines")+" of CONTENTS could not be read",
			cli.ExitIncomplete)
	}

	if opts.asJSON {
		o.json(report)
	}
}

func reportPath(name string, owners []vdb.Ownership) pathReport {
	report := pathReport{Path: name, Owners: make([]ownerReport, 0, len(owners))}

	for _, owner := range owners {
		claim := claimEntry

		switch {
		case owner.Flags&vdb.FlagParent != 0:
			claim = claimParent
		case owner.Flags&vdb.FlagTarget != 0:
			claim = claimTarget
		}

		report.Owners = append(report.Owners, ownerReport{
			packageReport: reportPackage(owner.Package), Claim: claim, Entry: reportEntry(owner.Entry),
		})
	}

	return report
}

// files tells the paths that each package recorded, of the kinds asked for, sorted as equery files sorts them.
func (o *output) files(ctx context.Context, database *vdb.DB, packages []vdb.Package, opts *options) {
	report := filesReport{Packages: make([]packageFiles, 0, len(packages))}
	several := len(packages) > 1

	for _, pkg := range packages {
		err := ctx.Err()
		if err != nil {
			o.problem(fmt.Errorf("list files: %w", err).Error(), cli.ExitIncomplete)

			break
		}

		entries, ok := o.entries(database, pkg, opts.kinds)
		if !ok {
			continue
		}

		if opts.asJSON {
			files := packageFiles{packageReport: reportPackage(pkg), Files: make([]entryReport, 0, len(entries))}
			for _, entry := range entries {
				files.Files = append(files.Files, reportEntry(entry))
			}

			report.Packages = append(report.Packages, files)

			continue
		}

		for _, entry := range entries {
			o.line(prefix(pkg, several) + describeEntry(entry))
		}
	}

	if opts.asJSON {
		o.json(report)
	}
}

// entries are the CONTENTS entries of pkg of the kinds asked for, sorted by path; not ok when CONTENTS could not
// be read. The malformed lines are told and skipped.
func (o *output) entries(database *vdb.DB, pkg vdb.Package, kinds map[vdb.EntryType]bool) ([]vdb.Entry, bool) {
	entries := make([]vdb.Entry, 0)

	skipped, err := database.Contents(pkg, func(entry vdb.Entry) error {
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
		o.problem(pkg.CPV.String()+": "+cli.Plural(skipped, "line", "lines")+" of CONTENTS could not be read",
			cli.ExitIncomplete)
	}

	// CONTENTS lists the paths in the order of the merge; sorted, those of a directory come together.
	slices.SortStableFunc(entries, func(a, b vdb.Entry) int { return cmp.Compare(a.Path, b.Path) })

	return entries, true
}

// describeEntry is the path of entry, with the target of a link after " -> ", as equery files writes them.
func describeEntry(entry vdb.Entry) string {
	if entry.Type == vdb.Sym {
		return cli.Quote(entry.Path) + " -> " + cli.Quote(entry.Target)
	}

	return cli.Quote(entry.Path)
}

// uses tells the USE flags that the ebuild of each package declares, and which of them it was built with.
func (o *output) uses(database *vdb.DB, packages []vdb.Package, asJSON bool) {
	report := usesReport{Packages: make([]packageUses, 0, len(packages))}
	several := len(packages) > 1

	for _, pkg := range packages {
		flags := useFlags(database, pkg)

		if asJSON {
			report.Packages = append(report.Packages, packageUses{packageReport: reportPackage(pkg), Flags: flags})

			continue
		}

		for _, flag := range flags {
			sign := "-"
			if flag.Enabled {
				sign = "+"
			}

			o.line(prefix(pkg, several) + sign + flag.Name)
		}
	}

	if asJSON {
		o.json(report)
	}
}

// useFlags are the flags of IUSE, without the sign of their default, sorted, and whether USE enabled each one.
// The flags that the profile adds to every package, such as the architecture, are not in IUSE: they are left out,
// as equery uses leaves them.
func useFlags(database *vdb.DB, pkg vdb.Package) []flagReport {
	enabled := map[string]bool{}
	for flag := range strings.FieldsSeq(database.Var(pkg, "USE")) {
		enabled[flag] = true
	}

	declared := strings.Fields(database.Var(pkg, "IUSE"))
	flags := make([]flagReport, 0, len(declared))

	for _, flag := range declared {
		name := strings.TrimLeft(flag, "+-")
		flags = append(flags, flagReport{Name: name, Enabled: enabled[name]})
	}

	slices.SortFunc(flags, func(a, b flagReport) int { return cmp.Compare(a.Name, b.Name) })

	return slices.CompactFunc(flags, func(a, b flagReport) bool { return a.Name == b.Name })
}
