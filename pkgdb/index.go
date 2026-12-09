package pkgdb

import (
	"cmp"
	"context"
	"fmt"
	"hash/maphash"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
)

// Flags record how the database knows a path.
type Flags uint16

// How a path is known. A path can carry several flags when several entries name it.
const (
	FlagDir Flags = 1 << iota
	FlagObj
	FlagSym
	FlagDev
	FlagFif
	// FlagTarget marks the target of a sym entry.
	FlagTarget
	// FlagParent marks a directory above an entry, or above the target of a sym entry, that no entry names itself.
	FlagParent
)

// SeveralPackages is the Owner.Package of a path that more than one package records.
const SeveralPackages = -1

// Owner tells which package records a path, and how.
type Owner struct {
	// Package is the index of the package in Index.Packages, or SeveralPackages.
	Package int
	Flags   Flags
}

// DirFact is a directory the database gives a role: a state directory or a keepdir.
type DirFact struct {
	Path string
	// Packages are the indexes in Index.Packages of the packages that record the directory.
	Packages []int
}

// Stats describe the database an index was built from.
type Stats struct {
	// MalformedPackages are the packages whose records have malformed lines, which were skipped.
	MalformedPackages []string
	Packages          int
	Entries           int
	Malformed         int
}

// IndexOptions select the directory facts an index collects.
type IndexOptions struct {
	// StatePrefixes are directories, such as /var/lib, whose subdirectories recorded by a dir entry are collected
	// as state directories: their contents are created by the program, not installed by the package.
	StatePrefixes []string
}

// Index answers whether the database records a path. It holds a 64-bit hash per path instead of the path, so a
// database of a million entries fits in a few tens of megabytes; the hash seed is random per process, so nobody
// can prepare a file name whose hash collides with a recorded one.
type Index struct {
	installed map[string]struct{}
	keepDirs  map[string][]int
	stateDirs map[string][]int
	parents   map[uint64]struct{}
	root      *fsroot.Root
	opts      IndexOptions
	packages  []Package
	entries   []indexEntry
	stats     Stats
	seed      maphash.Seed
}

type indexEntry struct {
	hash  uint64
	pkg   int32
	flags Flags
}

// BuildIndex reads the entries of every installed package of source. An unreadable record of a package is an
// error: an index that silently misses a package would report its files as unrecorded.
func BuildIndex(ctx context.Context, source Source, opts IndexOptions) (*Index, error) {
	packages, err := source.Packages(ctx)
	if err != nil {
		return nil, err
	}

	index := &Index{
		installed: make(map[string]struct{}, len(packages)),
		keepDirs:  map[string][]int{},
		stateDirs: map[string][]int{},
		parents:   map[uint64]struct{}{},
		root:      source.Root(),
		opts:      opts,
		packages:  packages,
		entries:   nil,
		stats:     Stats{MalformedPackages: nil, Packages: len(packages), Entries: 0, Malformed: 0},
		seed:      maphash.MakeSeed(),
	}

	for number, pkg := range packages {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("index installed packages: %w", err)
		}

		index.installed[pkg.Name] = struct{}{}

		skipped, err := source.Contents(pkg, func(entry Entry) error {
			index.add(number, entry)

			return nil
		})
		if err != nil {
			return nil, err
		}

		if skipped > 0 {
			index.stats.Malformed += skipped
			index.stats.MalformedPackages = append(index.stats.MalformedPackages, pkg.ID)
		}
	}

	index.compact()
	index.parents = nil

	return index, nil
}

// entryPath is the canonical path of an entry. Portage merges into a directory through a symbolic link
// to it, so a dir entry also resolves its final name; any other entry keeps it.
func entryPath(root *fsroot.Root, entry Entry) string {
	if entry.Type == Dir {
		return root.RealDir(entry.Path)
	}

	return Canonical(root, entry.Path)
}

func typeFlags(entryType EntryType) Flags {
	switch entryType {
	case Dir:
		return FlagDir
	case Obj:
		return FlagObj
	case Sym:
		return FlagSym
	case Dev:
		return FlagDev
	case Fif:
		return FlagFif
	default:
		return 0
	}
}

// Lookup reports whether the database records the canonical path name, as an entry, a link target or a
// directory above an entry.
func (x *Index) Lookup(name string) (Owner, bool) {
	hash := maphash.String(x.seed, name)

	position, found := slices.BinarySearchFunc(x.entries, hash, func(entry indexEntry, target uint64) int {
		return cmp.Compare(entry.hash, target)
	})
	if !found {
		return Owner{Package: 0, Flags: 0}, false
	}

	entry := x.entries[position]

	return Owner{Package: int(entry.pkg), Flags: entry.flags}, true
}

// Packages are the installed packages the index was built from, in database order.
func (x *Index) Packages() []Package {
	return x.packages
}

// Installed reports whether a version of the package named name, as Package.Name spells it, is installed.
func (x *Index) Installed(name string) bool {
	_, installed := x.installed[name]

	return installed
}

// KeepDirs are the directories that installed packages keep with a ".keep_" file, sorted by path.
func (x *Index) KeepDirs() []DirFact {
	return sortedFacts(x.keepDirs)
}

// StateDirs are the directories under IndexOptions.StatePrefixes that installed packages record, sorted by path.
func (x *Index) StateDirs() []DirFact {
	return sortedFacts(x.stateDirs)
}

// Stats describe the database the index was built from.
func (x *Index) Stats() Stats {
	return x.stats
}

func (x *Index) add(pkg int, entry Entry) {
	x.stats.Entries++

	raw := fsroot.Clean(entry.Path)
	canonical := entryPath(x.root, entry)
	flags := typeFlags(entry.Type)

	x.insert(raw, pkg, flags)

	if canonical != raw {
		x.insert(canonical, pkg, flags)
	}

	x.insertParents(canonical, pkg)

	switch entry.Type {
	case Sym:
		// The directories that hold the target exist for the link too.
		target := LinkTarget(x.root, canonical, entry.Target)
		x.insert(target, pkg, FlagTarget)
		x.insertParents(target, pkg)
	case Obj:
		x.noteKeepFile(canonical, pkg)
	case Dir:
		x.noteStateDir(canonical, pkg)
	case Dev, Fif:
	}
}

func (x *Index) insert(name string, pkg int, flags Flags) {
	x.entries = append(x.entries, indexEntry{
		hash:  maphash.String(x.seed, name),
		pkg:   int32(pkg), //nolint:gosec // Package counts are far below 2^31.
		flags: flags,
	})
}

// insertParents records the directories above name once each: they exist because the entries below them do.
func (x *Index) insertParents(name string, pkg int) {
	for dir := parent(name); dir != name; name, dir = dir, parent(dir) {
		hash := maphash.String(x.seed, dir)
		if _, seen := x.parents[hash]; seen {
			return
		}

		x.parents[hash] = struct{}{}
		x.insert(dir, pkg, FlagParent)
	}
}

// parent is the directory of the clean path name, as path.Dir gives it without cleaning it again.
func parent(name string) string {
	return name[:max(strings.LastIndexByte(name, '/'), 1)]
}

// noteKeepFile records the directory of a ".keep_<category>_<name>-<slot>" file that the package installed to
// keep an otherwise empty directory: the directory belongs to the package. The name it must have is only spelled
// for the few files whose name starts so.
func (x *Index) noteKeepFile(name string, pkg int) {
	const prefix = "/.keep_"

	slash := strings.LastIndexByte(name, '/')
	if !strings.HasPrefix(name[slash:], prefix) || x.packages[pkg].Slot == "" {
		return
	}

	// Only Portage keeps directories so: its packages have a slot, and a name with a category.
	installed := x.packages[pkg]
	slot, _, _ := strings.Cut(installed.Slot, "/")
	keep := prefix + strings.Replace(installed.Name, "/", "_", 1) + "-" + slot

	if name[slash:] == keep {
		addFact(x.keepDirs, parent(name), pkg)
	}
}

func (x *Index) noteStateDir(dir string, pkg int) {
	for _, prefix := range x.opts.StatePrefixes {
		if strings.HasPrefix(dir, strings.TrimSuffix(prefix, "/")+"/") {
			addFact(x.stateDirs, dir, pkg)

			return
		}
	}
}

// compact sorts the entries by hash and merges the entries of one path, so a lookup is a binary search.
func (x *Index) compact() {
	slices.SortFunc(x.entries, func(a, b indexEntry) int { return cmp.Compare(a.hash, b.hash) })

	merged := x.entries[:0]
	for _, entry := range x.entries {
		last := len(merged) - 1
		if last < 0 || merged[last].hash != entry.hash {
			merged = append(merged, entry)

			continue
		}

		merged[last].flags |= entry.flags
		if merged[last].pkg != entry.pkg {
			merged[last].pkg = SeveralPackages
		}
	}

	x.entries = slices.Clip(merged)
}

func addFact(facts map[string][]int, dir string, pkg int) {
	if !slices.Contains(facts[dir], pkg) {
		facts[dir] = append(facts[dir], pkg)
	}
}

func sortedFacts(facts map[string][]int) []DirFact {
	list := make([]DirFact, 0, len(facts))
	for dir, packages := range facts {
		list = append(list, DirFact{Path: dir, Packages: packages})
	}

	slices.SortFunc(list, func(a, b DirFact) int { return strings.Compare(a.Path, b.Path) })

	return list
}
