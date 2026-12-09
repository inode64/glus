package pkgdb

import (
	"context"

	"github.com/inode64/glus/fsroot"
)

// Package is an installed package, as any package manager names it.
type Package struct {
	// Name is what selections and rules name the package by: "category/name" in Portage, the package name, without
	// its architecture, in dpkg.
	Name string
	// Version is the version as the package manager spells it, with its revision, and with its epoch in dpkg.
	Version string
	// Upstream is the version of the program that the package installs, without what the package manager adds:
	// the revision, and the epoch in dpkg.
	Upstream string
	// Slot is Portage's "slot[/sub-slot]", or empty.
	Slot string
	// Repo is the repository the package was installed from, or empty when the database does not say.
	Repo string
	// ID names this installation in messages, and tells it from any other: "sys-apps/openrc-0.54-r1",
	// "libc6:i386=2.41-12".
	ID string
}

// String is the ID of the package.
func (p Package) String() string {
	return p.ID
}

// Neutral are the packages of a package manager as pkgdb names them.
func Neutral[P interface{ Neutral() Package }](packages []P) []Package {
	neutral := make([]Package, 0, len(packages))
	for _, pkg := range packages {
		neutral = append(neutral, pkg.Neutral())
	}

	return neutral
}

// Source is a database of installed packages.
type Source interface {
	// Root is the tree whose packages the database records.
	Root() *fsroot.Root
	// Packages lists the installed packages, sorted by name. A package that is being installed is not.
	Packages(ctx context.Context) ([]Package, error)
	// Contents calls visit for every entry that pkg recorded and returns how many records it skipped as malformed.
	Contents(pkg Package, visit func(Entry) error) (int, error)
	// Fingerprint changes when a package is installed or removed, so a scan can tell that the database changed
	// while it ran.
	Fingerprint() (string, error)
	// Busy lists what the package manager is installing or removing now, whose files are on disk but not
	// recorded yet.
	Busy(ctx context.Context) ([]string, error)
}
