// Package vdb reads the installed-package database of a Gentoo system, /var/db/pkg: which packages are
// installed and which paths each one recorded in its CONTENTS file.
package vdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
)

// DatabaseDir is the location of the installed-package database within a tree.
const DatabaseDir = "/var/db/pkg"

const (
	contentsFile = "CONTENTS"
	sizeFile     = "SIZE"
	// maskFile and binaryMaskFile are what Portage left out of the package when it installed it, and when it built its
	// binary package, of which SIZE does not know.
	maskFile       = "INSTALL_MASK"
	binaryMaskFile = "PKG_INSTALL_MASK"
	slotFile       = "SLOT"
	repositoryFile = "repository"
	mergingPrefix  = "-MERGING-"
	// maxMetadataSize bounds the small metadata files read whole, such as SLOT.
	maxMetadataSize = 4096
	// maxVarSize bounds the other metadata files, such as RDEPEND, which can list hundreds of atoms.
	maxVarSize = 1 << 20
)

// ErrNoDatabase reports a tree without an installed-package database.
var ErrNoDatabase = errors.New("no installed-package database")

// DB is the installed-package database of one tree.
type DB struct {
	root *fsroot.Root
	dir  string
}

// Package is an installed package.
type Package struct {
	CPV  atom.CPV
	Slot atom.Slot
	// Repo is the repository the package was installed from, or empty when the database does not say.
	Repo string
}

// Match describes the installed package for atom matching.
func (p Package) Match() atom.Match {
	return atom.Match{CPV: p.CPV, Slot: p.Slot, Repo: p.Repo}
}

// SlotAtom is the atom of the slot of the package, as "dev-lang/python:3.12", or of the package when the database does
// not say its slot.
func (p Package) SlotAtom() string {
	if p.Slot.Main == "" {
		return p.CPV.CP()
	}

	return p.CPV.CP() + ":" + p.Slot.Main
}

// ByCP groups pkgs by their category and name, in the order of pkgs.
func ByCP(pkgs []Package) map[string][]Package {
	grouped := map[string][]Package{}
	for _, pkg := range pkgs {
		grouped[pkg.CPV.CP()] = append(grouped[pkg.CPV.CP()], pkg)
	}

	return grouped
}

// Open finds the database of root.
func Open(root *fsroot.Root) (*DB, error) {
	dir, err := root.Realpath(DatabaseDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w in %s", ErrNoDatabase, root.Dir())
	}

	if err != nil {
		return nil, fmt.Errorf("open installed-package database: %w", err)
	}

	return &DB{root: root, dir: dir}, nil
}

// Packages lists the installed packages sorted by category and name. A package that is being merged, or whose
// directory has no CONTENTS file yet, is not installed: Busy reports it.
func (db *DB) Packages(ctx context.Context) ([]Package, error) {
	var packages []Package

	err := db.eachPackageDir(ctx, func(category, name string) error {
		if strings.HasPrefix(name, mergingPrefix) || !db.hasContents(category, name) {
			return nil
		}

		// A directory whose name is not a package version is not Portage's: it is ignored.
		cpv, err := atom.ParsePF(category, name)
		if err == nil {
			packages = append(packages, Package{CPV: cpv, Slot: atom.Slot{Main: "", Sub: ""}, Repo: ""})
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	// Keep directory order independent of the order in which the metadata reads finish.
	parallel.Each(ctx, parallel.Readers, len(packages), func(index int) {
		packages[index] = db.describe(packages[index].CPV)
	})

	err = ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("list installed packages: %w", err)
	}

	return packages, nil
}

// Busy lists the package directories of merges in progress: "-MERGING-" directories, but those of interrupted
// merges, and package directories without a CONTENTS file. Their files are on disk but not yet recorded.
func (db *DB) Busy(ctx context.Context) ([]string, error) {
	merges, err := db.Merges(ctx)
	if err != nil {
		return nil, err
	}

	stopped := map[string]bool{}

	for _, merge := range merges {
		stopped[merge.Dir] = merge.Interrupted
	}

	var busy []string

	err = db.eachPackageDir(ctx, func(category, name string) error {
		merging := strings.HasPrefix(name, mergingPrefix)
		if merging && !stopped[path.Join(db.dir, category, name)] || !merging && !db.hasContents(category, name) {
			busy = append(busy, category+"/"+name)
		}

		return nil
	})

	return busy, err
}

// Fingerprint identifies the set of installed packages: installing or removing one changes the modification
// time of its category directory.
func (db *DB) Fingerprint() (string, error) {
	categories, err := db.directories(db.dir)
	if err != nil {
		return "", fmt.Errorf("fingerprint installed-package database: %w", err)
	}

	names := []string{db.dir}
	for _, category := range categories {
		// The link to a category kept elsewhere does not change with it.
		names = append(names, db.root.RealDir(path.Join(db.dir, category)))
	}

	fingerprint, err := pkgdb.Fingerprint(db.root, "/", names)
	if err != nil {
		return "", fmt.Errorf("fingerprint installed-package database: %w", err)
	}

	return fingerprint, nil
}

// Contents calls visit for every entry that pkg recorded and returns how many malformed lines it skipped.
func (db *DB) Contents(pkg Package, visit func(pkgdb.Entry) error) (int, error) {
	return db.contents(pkg.CPV.String(), visit)
}

// Var reads a metadata file that Portage keeps for an installed package, such as RDEPEND, LICENSE or USE: its
// content without surrounding space, or empty when it is missing or unreadable.
func (db *DB) Var(pkg Package, name string) string {
	return db.readMetadata(path.Join(db.dir, pkg.CPV.Category, pkg.CPV.PF(), name), maxVarSize)
}

// Number is the integer that pkg records in the metadata file name, such as SIZE or BUILD_TIME, and whether it
// records one.
func (db *DB) Number(pkg Package, name string) (int64, bool) {
	number, err := strconv.ParseInt(db.Var(pkg, name), 10, 64)
	if err != nil {
		return 0, false
	}

	return number, true
}

// Flag is a USE flag that a package declares, and whether it was built with it.
type Flag struct {
	Name    string
	Enabled bool
}

// Flags are the flags of the IUSE of pkg, without the sign of their default, sorted, and whether its USE enabled
// each one. The flags that the profile adds to every package, such as the architecture, are not in IUSE: they are
// left out, as equery uses leaves them.
func (db *DB) Flags(pkg Package) []Flag {
	enabled := map[string]bool{}
	for flag := range strings.FieldsSeq(db.Var(pkg, "USE")) {
		enabled[flag] = true
	}

	declared := strings.Fields(db.Var(pkg, "IUSE"))
	flags := make([]Flag, 0, len(declared))

	for _, flag := range declared {
		name := strings.TrimLeft(flag, "+-")
		flags = append(flags, Flag{Name: name, Enabled: enabled[name]})
	}

	slices.SortFunc(flags, func(one, other Flag) int { return strings.Compare(one.Name, other.Name) })

	return slices.CompactFunc(flags, func(one, other Flag) bool { return one.Name == other.Name })
}

// Dependencies yields each metadata file in which pkg records its dependencies, with them as a tree reduced to the
// USE flags that pkg was built with. Portage records them with the conditions on USE flags resolved but the
// "|| ( )" groups kept. A file that cannot be read, or does not parse, goes to problem instead.
func (db *DB) Dependencies(pkg Package, problem func(key string, err error)) iter.Seq2[string, atom.Node] {
	return func(yield func(string, atom.Node) bool) {
		use := strings.Fields(db.Var(pkg, "USE"))
		enabled := func(flag string) bool { return slices.Contains(use, flag) }

		for _, key := range []string{"DEPEND", "RDEPEND", "PDEPEND", "BDEPEND", "IDEPEND"} {
			name := path.Join(db.dir, pkg.CPV.Category, pkg.CPV.PF(), key)

			text, err := db.root.ReadFileLimit(name, maxVarSize)
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}

			var tree atom.Node
			if err == nil {
				tree, err = atom.ParseDepString(string(text))
			}

			if err != nil {
				problem(key, err)

				continue
			}

			if !yield(key, tree.Reduce(enabled)) {
				return
			}
		}
	}
}

// contents reads the CONTENTS of the package whose directory is pkgDir, "category/PF".
func (db *DB) contents(pkgDir string, visit func(pkgdb.Entry) error) (int, error) {
	file, err := db.root.Open(path.Join(db.dir, pkgDir, contentsFile))
	if err != nil {
		return 0, fmt.Errorf("read contents of %s: %w", pkgDir, err)
	}

	skipped, err := ReadContents(file, visit)
	if err == nil && skipped == 0 && db.lostContents(file, pkgDir) {
		skipped = 1
	}

	closeErr := file.Close()

	if err != nil {
		return skipped, fmt.Errorf("read contents of %s: %w", pkgDir, err)
	}

	if closeErr != nil {
		return skipped, fmt.Errorf("read contents of %s: %w", pkgDir, closeErr)
	}

	return skipped, nil
}

// lostContents tells whether file, the CONTENTS of the package whose directory is pkgDir, is empty although the
// package installed files, as SIZE tells: Portage renames the file into place without waiting for the disk, so a
// crash may leave it empty. That of a virtual package is empty too, with a SIZE of 0, and INSTALL_MASK, or the
// PKG_INSTALL_MASK of the host that built it, which Portage keeps when they are set, may leave nothing of a package.
func (db *DB) lostContents(file *os.File, pkgDir string) bool {
	info, err := file.Stat()
	if err != nil || info.Size() > 0 {
		return false
	}

	dir := path.Join(db.dir, pkgDir)
	size, err := strconv.ParseInt(db.readMetadata(path.Join(dir, sizeFile), maxMetadataSize), 10, 64)

	return err == nil && size > 0 && db.readMetadata(path.Join(dir, maskFile), maxMetadataSize) == "" &&
		db.readMetadata(path.Join(dir, binaryMaskFile), maxMetadataSize) == ""
}

// eachPackageDir calls visit for every directory inside every category directory.
func (db *DB) eachPackageDir(ctx context.Context, visit func(category, name string) error) error {
	categories, err := db.directories(db.dir)
	if err != nil {
		return fmt.Errorf("list installed packages: %w", err)
	}

	for _, category := range categories {
		if !atom.ValidCategory(category) {
			continue
		}

		err = ctx.Err()
		if err != nil {
			return fmt.Errorf("list installed packages: %w", err)
		}

		err = db.eachPackageIn(category, visit)
		if err != nil {
			return err
		}
	}

	return nil
}

func (db *DB) eachPackageIn(category string, visit func(category, name string) error) error {
	packages, err := db.directories(path.Join(db.dir, category))
	if err != nil {
		return fmt.Errorf("list installed packages: %w", err)
	}

	for _, pkg := range packages {
		err = visit(category, pkg)
		if err != nil {
			return err
		}
	}

	return nil
}

func (db *DB) hasContents(category, name string) bool {
	_, err := db.root.Lstat(path.Join(db.dir, category, name, contentsFile))

	return err == nil
}

// describe reads the slot and repository of an installed package. Both are informative: a missing or
// unreadable file leaves the field empty.
func (db *DB) describe(cpv atom.CPV) Package {
	dir := path.Join(db.dir, cpv.Category, cpv.PF())

	slot, err := atom.ParseSlot(db.readMetadata(path.Join(dir, slotFile), maxMetadataSize))
	if err != nil {
		slot = atom.Slot{Main: "", Sub: ""}
	}

	return Package{CPV: cpv, Slot: slot, Repo: db.readMetadata(path.Join(dir, repositoryFile), maxMetadataSize)}
}

func (db *DB) readMetadata(name string, limit int64) string {
	content, err := db.root.ReadFileLimit(name, limit)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(content))
}

// directories are the names of the directories of dir, and of the links to directories, which Portage follows. A link
// that leads nowhere, as into a file system that is not mounted, counts too: a category that cannot be read is an
// error, and a package without its CONTENTS is one that Busy reports.
func (db *DB) directories(dir string) ([]string, error) {
	entries, err := db.root.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(entries))

	for _, entry := range entries {
		isDir := entry.IsDir()

		if entry.Type()&fs.ModeSymlink != 0 {
			info, err := db.root.Stat(path.Join(dir, entry.Name()))
			if err != nil {
				names = append(names, entry.Name())

				continue
			}

			isDir = info.IsDir()
		}

		if isDir {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}
