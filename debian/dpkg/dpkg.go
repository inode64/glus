package dpkg

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
)

// The files of the database within a tree.
const (
	DatabaseDir = "/var/lib/dpkg"
	// StatusFile is the file of DatabaseDir that records every package.
	StatusFile     = "status"
	updatesDir     = "updates"
	infoDir        = "info"
	diversionsFile = "diversions"
	// linesPerDiversion are the lines that record a diversion.
	linesPerDiversion = 3
)

// ErrNoDatabase reports a tree without dpkg's database.
var ErrNoDatabase = errors.New("no dpkg database")

// DB is the database of dpkg of one tree.
type DB struct {
	root *fsroot.Root
	dir  string
}

// Diversion moves the file that packages install at a path to another one, so that a package or the
// administrator can put their own file at the path.
type Diversion struct {
	From string
	To   string
	// By is the package that made the diversion, whose own file stays at From, or ":" for the administrator.
	By string
}

// Open finds the database of root.
func Open(root *fsroot.Root) (*DB, error) {
	dir, err := root.Realpath(DatabaseDir)
	if err == nil {
		_, err = root.Lstat(path.Join(dir, StatusFile))
	}

	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w in %s", ErrNoDatabase, root.Dir())
	}

	if err != nil {
		return nil, fmt.Errorf("open dpkg database: %w", err)
	}

	return &DB{root: root, dir: dir}, nil
}

// OpenPackages reads the record of every package of the database of root, as Packages does.
func OpenPackages(ctx context.Context, root *fsroot.Root) ([]Package, error) {
	db, err := Open(root)
	if err != nil {
		return nil, err
	}

	return db.Packages(ctx)
}

// Root is the tree of the database.
func (db *DB) Root() *fsroot.Root {
	return db.root
}

// Packages reads the record of every package, sorted by name and architecture, as dpkg-query does: the status
// file, and over it the records of the updates journal, which dpkg writes before it folds them in.
func (db *DB) Packages(ctx context.Context) ([]Package, error) {
	records, err := db.readStatus(path.Join(db.dir, StatusFile))
	if err != nil {
		return nil, err
	}

	updates, err := db.journal()
	if err != nil {
		return nil, err
	}

	for _, name := range updates {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("read dpkg database: %w", err)
		}

		updated, err := db.readStatus(path.Join(db.dir, updatesDir, name))
		if err != nil {
			return nil, err
		}

		for _, pkg := range updated {
			at := slices.IndexFunc(records, func(record Package) bool { return sameInstance(record, pkg) })
			if at < 0 {
				records = append(records, pkg)
			} else {
				records[at] = pkg
			}
		}
	}

	slices.SortStableFunc(records, func(a, b Package) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Architecture, b.Architecture))
	})

	return records, nil
}

// sameInstance tells whether two records are of one installation: a package of Multi-Arch "same" has one per
// architecture, any other a single one.
func sameInstance(a, b Package) bool {
	return a.Name == b.Name &&
		(a.MultiArch != multiArchSame || b.MultiArch != multiArchSame || a.Architecture == b.Architecture)
}

// Diversions reads the diversions that dpkg-divert records: three lines each, the path, where its file goes and
// the package that diverted it. A tree without diversions has none.
func (db *DB) Diversions() ([]Diversion, error) {
	var (
		diversions []Diversion
		lines      []string
	)

	err := db.readLines(path.Join(db.dir, diversionsFile), func(line string) {
		lines = append(lines, line)
		if len(lines) == linesPerDiversion {
			diversions = append(diversions, Diversion{From: lines[0], To: lines[1], By: lines[2]})
			lines = lines[:0]
		}
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read dpkg diversions: %w", err)
	}

	return diversions, nil
}

// Fingerprint identifies the state of the database: dpkg rewrites the status file or the journal, and adds or
// removes files of its info directory, whenever it installs or removes a package.
func (db *DB) Fingerprint() (string, error) {
	hash := sha256.New()

	for _, name := range []string{StatusFile, updatesDir, infoDir} {
		info, err := db.root.Lstat(path.Join(db.dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", fmt.Errorf("fingerprint dpkg database: %w", err)
		}

		_, err = io.WriteString(hash, name+" "+strconv.FormatInt(info.ModTime().UnixNano(), decimal)+" "+
			strconv.FormatInt(info.Size(), decimal)+"\n")
		if err != nil {
			return "", fmt.Errorf("fingerprint dpkg database: %w", err)
		}
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

// List reads the paths that pkg installed, as its list file in the info directory records them, without the
// root directory that every list begins with. A package that left only its configuration files has none.
func (db *DB) List(pkg Package) ([]string, error) {
	var paths []string

	err := db.readLines(db.infoFile(pkg, "list"), func(name string) {
		if name != "" && name != "/." {
			paths = append(paths, name)
		}
	})
	if errors.Is(err, fs.ErrNotExist) && pkg.State == ConfigFiles {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the files of %s: %w", pkg.ID(), err)
	}

	return paths, nil
}

// Checksums reads the MD5 checksums that pkg records of its files, by path. A package without a md5sums file
// records none.
func (db *DB) Checksums(pkg Package) (map[string]string, error) {
	sums := map[string]string{}

	// Each line is the checksum, two spaces and the path without its leading slash.
	err := db.readLines(db.infoFile(pkg, "md5sums"), func(line string) {
		sum, name, found := strings.Cut(line, "  ")
		if found && name != "" {
			sums["/"+strings.TrimPrefix(name, "/")] = sum
		}
	})
	if errors.Is(err, fs.ErrNotExist) {
		return sums, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the checksums of %s: %w", pkg.ID(), err)
	}

	return sums, nil
}

func (db *DB) readStatus(name string) ([]Package, error) {
	file, err := db.root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("read dpkg database: %w", err)
	}

	packages, err := ReadStatus(file)

	err = errors.Join(err, file.Close())
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	return packages, nil
}

// journal lists the files of the updates journal in the order dpkg applies them: numbered, the lowest first.
func (db *DB) journal() ([]string, error) {
	entries, err := db.root.ReadDir(path.Join(db.dir, updatesDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read dpkg database: %w", err)
	}

	var names []string

	for _, entry := range entries {
		if strings.Trim(entry.Name(), "0123456789") == "" && entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}

	// Numbers of the same length without leading zeros compare as strings do.
	slices.SortFunc(names, func(a, b string) int {
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")

		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	})

	return names, nil
}

// readLines calls visit with each line of the file name.
func (db *DB) readLines(name string, visit func(string)) error {
	file, err := db.root.Open(name)
	if err != nil {
		return err
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, maxLineSize)

	for scanner.Scan() {
		visit(scanner.Text())
	}

	return errors.Join(scanner.Err(), file.Close())
}

func (db *DB) infoFile(pkg Package, suffix string) string {
	return path.Join(db.dir, infoDir, pkg.InfoName()+"."+suffix)
}
