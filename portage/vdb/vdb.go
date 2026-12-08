// Package vdb reads the installed-package database of a Gentoo system, /var/db/pkg: which packages are
// installed and which paths each one recorded in its CONTENTS file.
package vdb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
)

// DatabaseDir is the location of the installed-package database within a tree.
const DatabaseDir = "/var/db/pkg"

const (
	contentsFile   = "CONTENTS"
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
	// reading holds a token for each entry that Verify is checking, which bounds the files read at once to the
	// processors, as many as qcheck checked one package at a time each.
	reading chan struct{}
	dir     string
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

	return &DB{root: root, reading: make(chan struct{}, runtime.GOMAXPROCS(0)), dir: dir}, nil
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
			packages = append(packages, db.describe(cpv))
		}

		return nil
	})

	return packages, err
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
// time of its category directory, so comparing fingerprints taken before and after a scan detects a merge
// that ran meanwhile.
func (db *DB) Fingerprint() (string, error) {
	hash := sha256.New()

	categories, err := db.root.ReadDir(db.dir)
	if err != nil {
		return "", fmt.Errorf("fingerprint installed-package database: %w", err)
	}

	for _, dir := range append([]string{"."}, names(categories)...) {
		info, err := db.root.Lstat(path.Join(db.dir, dir))
		if err != nil {
			return "", fmt.Errorf("fingerprint installed-package database: %w", err)
		}

		_, err = io.WriteString(hash, dir+" "+strconv.FormatInt(info.ModTime().UnixNano(), decimal)+"\n")
		if err != nil {
			return "", fmt.Errorf("fingerprint installed-package database: %w", err)
		}
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Contents calls visit for every entry that pkg recorded and returns how many malformed lines it skipped.
func (db *DB) Contents(pkg Package, visit func(Entry) error) (int, error) {
	file, err := db.root.Open(path.Join(db.dir, pkg.CPV.Category, pkg.CPV.PF(), contentsFile))
	if err != nil {
		return 0, fmt.Errorf("read contents of %s: %w", pkg.CPV, err)
	}

	skipped, err := ReadContents(file, visit)
	closeErr := file.Close()

	if err != nil {
		return skipped, fmt.Errorf("read contents of %s: %w", pkg.CPV, err)
	}

	if closeErr != nil {
		return skipped, fmt.Errorf("read contents of %s: %w", pkg.CPV, closeErr)
	}

	return skipped, nil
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
// "|| ( )" groups kept. A file that does not parse goes to problem instead.
func (db *DB) Dependencies(pkg Package, problem func(key string, err error)) iter.Seq2[string, atom.Node] {
	return func(yield func(string, atom.Node) bool) {
		use := strings.Fields(db.Var(pkg, "USE"))
		enabled := func(flag string) bool { return slices.Contains(use, flag) }

		for _, key := range []string{"DEPEND", "RDEPEND", "PDEPEND", "BDEPEND", "IDEPEND"} {
			tree, err := atom.ParseDepString(db.Var(pkg, key))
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

// eachPackageDir calls visit for every directory inside every category directory.
func (db *DB) eachPackageDir(ctx context.Context, visit func(category, name string) error) error {
	categories, err := db.root.ReadDir(db.dir)
	if err != nil {
		return fmt.Errorf("list installed packages: %w", err)
	}

	for _, category := range categories {
		if !category.IsDir() || !atom.ValidCategory(category.Name()) {
			continue
		}

		err = ctx.Err()
		if err != nil {
			return fmt.Errorf("list installed packages: %w", err)
		}

		err = db.eachPackageIn(category.Name(), visit)
		if err != nil {
			return err
		}
	}

	return nil
}

func (db *DB) eachPackageIn(category string, visit func(category, name string) error) error {
	packages, err := db.root.ReadDir(path.Join(db.dir, category))
	if err != nil {
		return fmt.Errorf("list installed packages: %w", err)
	}

	for _, pkg := range packages {
		if !pkg.IsDir() {
			continue
		}

		err = visit(category, pkg.Name())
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

func names(entries []fs.DirEntry) []string {
	list := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			list = append(list, entry.Name())
		}
	}

	return list
}
