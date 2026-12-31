package querycmd

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

type sizesReport struct {
	Packages []packageSize `json:"packages"`
	Size     int64         `json:"size"`
}

type packageSize struct {
	packageReport

	Size  int64 `json:"size"`
	Files int   `json:"files"`
}

// sizes tells how much each package takes, the largest first: the size of the files it installed, which Portage
// records in SIZE when it merges a package, or, without it, the size of the files of CONTENTS that are there now,
// and how many files those are.
func (o *output) sizes(ctx context.Context, root *fsroot.Root, database *vdb.DB, packages []vdb.Package, asJSON bool) {
	kinds := objects()

	report, ok := o.measureAll(ctx, packages, func(pkg vdb.Package) (packageSize, bool) {
		return o.packageSize(root, database, pkg, kinds)
	})
	if ok {
		o.writeSizes(report, asJSON)
	}
}

// measureAll measures each package with measure, and sorts them the largest first.
func (o *output) measureAll[P any](
	ctx context.Context, packages []P, measure func(P) (packageSize, bool),
) (sizesReport, bool) {
	report := sizesReport{Packages: make([]packageSize, 0, len(packages)), Size: 0}

	for _, pkg := range packages {
		err := ctx.Err()
		if err != nil {
			o.problem(fmt.Errorf("measure the packages: %w", err).Error(), cli.ExitIncomplete)

			return report, false
		}

		measured, ok := measure(pkg)
		if ok {
			report.Packages = append(report.Packages, measured)
			report.Size += measured.Size
		}
	}

	slices.SortStableFunc(report.Packages, func(one, other packageSize) int {
		return cmp.Or(cmp.Compare(other.Size, one.Size), strings.Compare(one.Package, other.Package))
	})

	return report, true
}

// writeSizes writes a line for each package of report, and their sum.
func (o *output) writeSizes(report sizesReport, asJSON bool) {
	if asJSON {
		o.json(report)

		return
	}

	for _, pkg := range report.Packages {
		o.line(fmt.Sprintf("%7s  %s (%s)", cli.Human(pkg.Size), pkg.Package, cli.Plural(pkg.Files, "file", "files")))
	}

	o.line(cli.Plural(len(report.Packages), "package", "packages") + ", " + cli.Human(report.Size))
}

// objects selects the files of CONTENTS.
func objects() map[pkgdb.EntryType]bool {
	kinds := make(map[pkgdb.EntryType]bool)
	kinds[pkgdb.Obj] = true

	return kinds
}

// packageSize measures pkg; not ok when its CONTENTS could not be read.
func (o *output) packageSize(
	root *fsroot.Root, database *vdb.DB, pkg vdb.Package, kinds map[pkgdb.EntryType]bool,
) (packageSize, bool) {
	size, recorded := database.Number(pkg, "SIZE")

	entries, ok := o.entries(database.Source(), pkg.Neutral(), kinds)
	if !ok {
		return packageSize{packageReport: reportPackage(pkg.Neutral()), Size: 0, Files: 0}, false
	}

	if !recorded {
		size = o.onDisk(root, entries)
	}

	return packageSize{packageReport: reportPackage(pkg.Neutral()), Size: size, Files: len(entries)}, true
}

// onDisk is the size of the files of entries that are there now.
func (o *output) onDisk(root *fsroot.Root, entries []pkgdb.Entry) int64 {
	var size int64

	for _, entry := range entries {
		info, err := root.Lstat(entry.Path)
		switch {
		case err == nil:
			size += info.Size()
		case fsroot.Absent(err):
		default:
			o.problem(err.Error(), cli.ExitIncomplete)
		}
	}

	return size
}
