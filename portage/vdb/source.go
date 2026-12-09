package vdb

import (
	"context"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
)

// Neutral is the package as pkgdb names any package. Its ID is "category/name-version[-rN]", which is also the
// directory of the package in the database.
func (p Package) Neutral() pkgdb.Package {
	return pkgdb.Package{
		Name:     p.CPV.CP(),
		Version:  p.CPV.VR(),
		Upstream: p.CPV.Version,
		Slot:     p.Slot.String(),
		Repo:     p.Repo,
		ID:       p.CPV.String(),
	}
}

// FromNeutral is the package that Neutral made pkg from.
func FromNeutral(pkg pkgdb.Package) (Package, error) {
	cpv, err := atom.ParseCPV(pkg.ID)
	if err != nil {
		return Package{}, err
	}

	// The slot is informative, as describe reads it.
	slot, err := atom.ParseSlot(pkg.Slot)
	if err != nil {
		slot = atom.Slot{Main: "", Sub: ""}
	}

	return Package{CPV: cpv, Slot: slot, Repo: pkg.Repo}, nil
}

// Source is the database as a pkgdb.Source.
func (db *DB) Source() *Source {
	return &Source{db: db}
}

// Source is the database read through pkgdb.
type Source struct {
	db *DB
}

var _ pkgdb.Source = (*Source)(nil)

// Root is the tree of the database.
func (s *Source) Root() *fsroot.Root {
	return s.db.root
}

// Packages lists the installed packages as DB.Packages does.
func (s *Source) Packages(ctx context.Context) ([]pkgdb.Package, error) {
	installed, err := s.db.Packages(ctx)
	if err != nil {
		return nil, err
	}

	packages := make([]pkgdb.Package, len(installed))
	for index, pkg := range installed {
		packages[index] = pkg.Neutral()
	}

	return packages, nil
}

// Contents reads the CONTENTS of pkg.
func (s *Source) Contents(pkg pkgdb.Package, visit func(pkgdb.Entry) error) (int, error) {
	return s.db.contents(pkg.ID, visit)
}

// Fingerprint is DB.Fingerprint.
func (s *Source) Fingerprint() (string, error) {
	return s.db.Fingerprint()
}

// Busy is DB.Busy.
func (s *Source) Busy(ctx context.Context) ([]string, error) {
	return s.db.Busy(ctx)
}
