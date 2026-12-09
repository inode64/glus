package kernels

import (
	"context"
	"slices"
	"strings"

	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// External is an installed package that builds kernel modules out of the tree of the kernel, as nvidia-drivers or
// DAHDI do, with the releases of the kernels that it holds modules for, the newest first.
type External struct {
	Package  string
	Releases []string
}

// ExternalModules lists the installed packages that inherit linux-mod-r1, or the older linux-mod, and installed
// modules, with the kernels they built them for, as their files below /lib/modules tell. A kernel that a package
// has no modules for cannot load them: emerge @module-rebuild builds them for another kernel.
func ExternalModules(ctx context.Context, database *vdb.DB) ([]External, error) {
	installed, err := database.Packages(ctx)
	if err != nil {
		return nil, err
	}

	var list []External

	for _, pkg := range installed {
		eclasses := strings.Fields(database.Var(pkg, "INHERITED"))
		if !slices.Contains(eclasses, "linux-mod-r1") && !slices.Contains(eclasses, "linux-mod") {
			continue
		}

		var releases []string

		_, err = database.Contents(pkg, func(entry pkgdb.Entry) error {
			if release := moduleRelease(entry); release != "" && !slices.Contains(releases, release) {
				releases = append(releases, release)
			}

			return nil
		})
		if err != nil {
			return nil, err
		}

		// A package that may build modules, and was built without them, as nvidia-drivers with USE=-modules.
		if len(releases) == 0 {
			continue
		}

		slices.SortFunc(releases, func(one, other string) int { return CompareVersions(other, one) })
		list = append(list, External{Package: pkg.CPV.String(), Releases: releases})
	}

	return list, nil
}

// moduleRelease is the release of the kernel whose modules hold the file of entry, or empty: the directory below
// /lib/modules, or /usr/lib/modules where /lib is merged into /usr.
func moduleRelease(entry pkgdb.Entry) string {
	if entry.Type != pkgdb.Obj {
		return ""
	}

	for _, dir := range []string{ModulesDir, "/usr" + ModulesDir} {
		if rest, found := strings.CutPrefix(entry.Path, dir+"/"); found {
			release, _, file := strings.Cut(rest, "/")
			if file {
				return release
			}
		}
	}

	return ""
}

// Lacking are the packages of list that hold no modules for the kernel release.
func Lacking(list []External, release string) []External {
	return slices.DeleteFunc(slices.Clone(list), func(item External) bool {
		return slices.Contains(item.Releases, release)
	})
}

// String names the package with the kernels it holds modules for, as "=sys-kernel/driver-1 (6.12.4-gentoo)".
func (e External) String() string {
	return "=" + e.Package + " (" + strings.Join(e.Releases, ", ") + ")"
}
