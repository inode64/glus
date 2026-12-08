package querycmd

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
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
	report := sizesReport{Packages: make([]packageSize, 0, len(packages)), Size: 0}

	for _, pkg := range packages {
		err := ctx.Err()
		if err != nil {
			o.problem(fmt.Errorf("measure the packages: %w", err).Error(), cli.ExitIncomplete)

			break
		}

		measured, ok := o.packageSize(root, database, pkg)
		if ok {
			report.Packages = append(report.Packages, measured)
			report.Size += measured.Size
		}
	}

	slices.SortStableFunc(report.Packages, func(one, other packageSize) int {
		return cmp.Or(cmp.Compare(other.Size, one.Size), strings.Compare(one.Package, other.Package))
	})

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
func objects() map[vdb.EntryType]bool {
	kinds := make(map[vdb.EntryType]bool)
	kinds[vdb.Obj] = true

	return kinds
}

// packageSize measures pkg; not ok when its CONTENTS could not be read.
func (o *output) packageSize(root *fsroot.Root, database *vdb.DB, pkg vdb.Package) (packageSize, bool) {
	recorded, err := strconv.ParseInt(strings.TrimSpace(database.Var(pkg, "SIZE")), 10, 64)
	measure := err != nil

	var size int64

	entries, ok := o.entries(database, pkg, objects())
	if !ok {
		return packageSize{packageReport: reportPackage(pkg), Size: 0, Files: 0}, false
	}

	if !measure {
		size = recorded
	} else {
		for _, entry := range entries {
			info, err := root.Lstat(entry.Path)
			if err == nil {
				size += info.Size()
			}
		}
	}

	return packageSize{packageReport: reportPackage(pkg), Size: size, Files: len(entries)}, true
}
