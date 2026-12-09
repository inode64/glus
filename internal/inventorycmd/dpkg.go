package inventorycmd

import (
	"cmp"
	"context"
	"io"
	"strconv"
	"strings"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
)

// dpkgInventory is the inventory of a system of Debian or Ubuntu, without the fields of Portage.
type dpkgInventory struct {
	Host   string `json:"host"`
	Kernel string `json:"kernel"`
	// Distribution, Version and Codename are the ID, VERSION_ID and VERSION_CODENAME of os-release, and Name its
	// PRETTY_NAME.
	Distribution string          `json:"distribution"`
	Version      string          `json:"version"`
	Codename     string          `json:"codename"`
	Name         string          `json:"name"`
	Arch         string          `json:"arch"`
	Packages     []dpkgInstalled `json:"packages"`
}

type dpkgInstalled struct {
	// id is the name of the package, with its version, as apt names it.
	id           string
	Package      string `json:"package"`
	Version      string `json:"version"`
	Architecture string `json:"architecture"`
	// Manual tells that the package was asked for, not installed by apt as a dependency of another.
	Manual bool `json:"manual"`
	Held   bool `json:"held"`
}

// runDpkg tells the system at root of Debian or Ubuntu, of release, and its installed packages.
func runDpkg(ctx context.Context, root *fsroot.Root, release distro.Release, opts options,
	stdout, stderr io.Writer,
) int {
	database, err := dpkg.Open(root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	status := cli.ExitOK

	// Without the marks of apt, every package counts as asked for, as apt-mark showmanual counts it.
	auto, err := apt.AutoInstalled(root)
	if err != nil {
		status = cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	found := &dpkgInventory{
		Host: hostname(), Kernel: kernels.Running(root), Distribution: release.ID, Version: release.VersionID,
		Codename: release.Codename, Name: release.PrettyName, Arch: dpkg.NativeArchitecture(packages),
		Packages: make([]dpkgInstalled, 0, len(packages)),
	}

	for _, pkg := range packages {
		if !pkg.Present() || pkg.State == dpkg.ConfigFiles {
			continue
		}

		// apt marks the packages of architecture "all" with that of the system.
		marked := pkg.Architecture
		if marked == "all" {
			marked = found.Arch
		}

		found.Packages = append(found.Packages, dpkgInstalled{
			id: pkg.ID(), Package: pkg.Name, Version: pkg.Version, Architecture: pkg.Architecture,
			Manual: !auto[pkg.Name+":"+marked], Held: pkg.Held(),
		})
	}

	if opts.asJSON {
		return cli.WriteJSON(stdout, stderr, command, found, status)
	}

	return cli.Write(stdout, found.text(), status)
}

// text words the inventory as lines: the system, then a package per line, with whether it was asked for and is
// held.
func (i *dpkgInventory) text() string {
	manual, held := 0, 0
	lines := make([]string, 0, len(i.Packages))

	for _, pkg := range i.Packages {
		var marks []string

		if pkg.Manual {
			manual++

			marks = append(marks, "manual")
		}

		if pkg.Held {
			held++

			marks = append(marks, "held")
		}

		line := "  " + pkg.id
		if len(marks) > 0 {
			line += " [" + strings.Join(marks, " ") + "]"
		}

		lines = append(lines, line+"\n")
	}

	head := "Host: " + i.Host + "\nKernel: " + i.Kernel + "\nDistribution: " +
		cmp.Or(i.Name, i.Distribution+" "+i.Version) + "\nRelease: " +
		strings.TrimSpace(i.Distribution+" "+i.Version+" "+i.Codename) + "\nArchitecture: " + i.Arch +
		"\nPackages: " + strconv.Itoa(len(i.Packages)) + ", " + strconv.Itoa(manual) + " asked for, " +
		strconv.Itoa(held) + " held\n"

	return head + strings.Join(lines, "")
}
