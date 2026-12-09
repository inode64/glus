package dpkg

import (
	"context"
	"io/fs"
	"path"
	"slices"
	"sync"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
)

// Neutral is the package as pkgdb names any package: by its name alone, which the rules and selections use for
// every architecture, and with the ID of apt.
func (p Package) Neutral() pkgdb.Package {
	return pkgdb.Package{
		Name: p.Name, Version: p.Version, Upstream: Upstream(p.Version), Slot: "", Repo: "", ID: p.ID(),
	}
}

// Source is the database read through pkgdb. Its packages are those whose files are on disk, the configuration
// files that a removed package left included: dpkg still records them as its own.
type Source struct {
	db *DB
	// records are the packages by ID, as Packages last read them, for Contents.
	records map[string]Package
	// diversions are read once, by the path they divert.
	diversions map[string]Diversion
	lock       sync.Mutex
	diverted   bool
}

var _ pkgdb.Source = (*Source)(nil)

// Source is the database as a pkgdb.Source.
func (db *DB) Source() *Source {
	return &Source{db: db, records: map[string]Package{}, diversions: nil, lock: sync.Mutex{}, diverted: false}
}

// Root is the tree of the database.
func (s *Source) Root() *fsroot.Root {
	return s.db.root
}

// Packages lists the packages whose files are on disk.
func (s *Source) Packages(ctx context.Context) ([]pkgdb.Package, error) {
	records, err := s.db.Packages(ctx)
	if err != nil {
		return nil, err
	}

	return s.Load(records), nil
}

// Load takes records, which the database read, for the packages whose contents the source finds, and lists those
// whose files are on disk, as Packages does.
func (s *Source) Load(records []Package) []pkgdb.Package {
	s.lock.Lock()
	defer s.lock.Unlock()

	var packages []pkgdb.Package

	for _, record := range records {
		if record.Present() {
			s.records[record.ID()] = record
			packages = append(packages, record.Neutral())
		}
	}

	return packages
}

// Contents calls visit for every path that pkg installed. dpkg records the checksums of its files and of its
// configuration files, but not the kind of the other paths: a path with others below it is a directory, and the
// tree tells the kind of the rest, as a symbolic link with its target.
func (s *Source) Contents(pkg pkgdb.Package, visit func(pkgdb.Entry) error) (int, error) {
	s.lock.Lock()
	record, found := s.records[pkg.ID]
	s.lock.Unlock()

	if !found {
		return 0, fs.ErrNotExist
	}

	names, err := s.db.List(record)
	if err != nil {
		return 0, err
	}

	sums, err := s.db.Checksums(record)
	if err != nil {
		return 0, err
	}

	diversions, err := s.divert()
	if err != nil {
		return 0, err
	}

	for _, conffile := range record.Conffiles {
		if _, listed := sums[conffile.Path]; !listed {
			sums[conffile.Path] = conffile.MD5
		}

		// dpkg rewrites the list of a removed package with the configuration files that it left, but a package
		// may have lost its list. Those to remove on upgrade it removed already.
		if record.State == ConfigFiles && !conffile.RemoveOnUpgrade && !slices.Contains(names, conffile.Path) {
			names = append(names, conffile.Path)
		}
	}

	parents := map[string]struct{}{}
	for _, name := range names {
		parents[path.Dir(name)] = struct{}{}
	}

	for _, name := range names {
		err = visit(s.entry(name, sums, parents, divertedName(diversions, name, record.Name)))
		if err != nil {
			return 0, err
		}
	}

	return 0, nil
}

// Fingerprint is DB.Fingerprint.
func (s *Source) Fingerprint() (string, error) {
	return s.db.Fingerprint()
}

// Busy lists the packages that dpkg left between two states, as name and state.
func (s *Source) Busy(ctx context.Context) ([]string, error) {
	records, err := s.db.Packages(ctx)
	if err != nil {
		return nil, err
	}

	var busy []string

	for _, record := range records {
		if record.Unfinished() {
			busy = append(busy, record.ID()+" ("+record.State+")")
		}
	}

	return busy, nil
}

// OnDisk is where the file name that pkg records is, once a diversion of another package or of the administrator
// moved it.
func (s *Source) OnDisk(pkg Package, name string) (string, error) {
	diversions, err := s.divert()
	if err != nil {
		return "", err
	}

	return divertedName(diversions, name, pkg.Name), nil
}

// entry is the entry of name, recorded by a package with sums and parents, whose file is at onDisk.
func (s *Source) entry(name string, sums map[string]string, parents map[string]struct{}, onDisk string) pkgdb.Entry {
	entry := pkgdb.Entry{Path: onDisk, Target: "", MD5: "", MTime: 0, Type: pkgdb.Obj}

	if sum, found := sums[name]; found {
		// "newconffile" stands for the checksum while dpkg installs the file.
		if sum != "newconffile" {
			entry.MD5 = sum
		}

		return entry
	}

	if _, isParent := parents[name]; isParent {
		entry.Type = pkgdb.Dir

		return entry
	}

	info, err := s.db.root.Lstat(onDisk)
	if err != nil {
		// A file that dpkg's filters left out, or that is gone: the package records a file there.
		return entry
	}

	switch kind := pkgdb.TypeOf(info.Mode()); kind {
	case pkgdb.Sym:
		target, err := s.db.root.Readlink(onDisk)
		if err == nil {
			entry.Type, entry.Target = pkgdb.Sym, target
		}
	case pkgdb.Dir, pkgdb.Fif, pkgdb.Dev:
		entry.Type = kind
	case pkgdb.Obj:
		// A regular file, and a socket, which no entry records, stay the file the entry began as.
	}

	return entry
}

// divert reads the diversions on first use.
func (s *Source) divert() (map[string]Diversion, error) {
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.diverted {
		return s.diversions, nil
	}

	diversions, err := s.db.Diversions()
	if err != nil {
		return nil, err
	}

	s.diversions = make(map[string]Diversion, len(diversions))
	for _, diversion := range diversions {
		s.diversions[diversion.From] = diversion
	}

	s.diverted = true

	return s.diversions, nil
}

// divertedName is where the file that name records lives: diverted, unless the package that installs it made the
// diversion.
func divertedName(diversions map[string]Diversion, name, pkg string) string {
	diversion, found := diversions[name]
	if !found || diversion.By == pkg {
		return name
	}

	return diversion.To
}
