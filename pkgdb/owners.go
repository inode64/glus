package pkgdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/inode64/glus/fsroot"
)

// errFound stops reading the entries of a package once they name every path sought.
var errFound = errors.New("found")

// Ownership is one package's claim on a path, with the entry that makes it.
type Ownership struct {
	Package Package
	Entry   Entry
	Flags   Flags
}

// Unread is a package whose records hold lines that could not be read: they may record a path sought.
type Unread struct {
	Package Package
	Lines   int
}

// FindOwners reads the entries of every package to tell exactly which packages record target, spelled like
// Canonical, and through which entry. It is slow, but unlike an Index it cannot be fooled by a hash collision. The
// lines that cannot be read are skipped.
func FindOwners(ctx context.Context, source Source, target string) ([]Ownership, error) {
	owners, _, err := FindOwnersOf(ctx, source, []string{target})
	if err != nil {
		return nil, err
	}

	return owners[0], nil
}

// FindOwnersOf is FindOwners for several targets: it reads the entries of every package once, and returns the
// claims on each target in the order of targets, and the packages whose records held lines that could not be read.
func FindOwnersOf(ctx context.Context, source Source, targets []string) ([][]Ownership, []Unread, error) {
	cleaned := make([]string, len(targets))
	for index, target := range targets {
		cleaned[index] = fsroot.Clean(target)
	}

	packages, err := source.Packages(ctx)
	if err != nil {
		return nil, nil, err
	}

	owners := make([][]Ownership, len(targets))

	var unread []Unread

	for _, pkg := range packages {
		err = ctx.Err()
		if err != nil {
			return nil, nil, fmt.Errorf("find owners: %w", err)
		}

		found, skipped, err := ownerships(source, pkg, cleaned)
		if err != nil {
			return nil, nil, err
		}

		if skipped > 0 {
			unread = append(unread, Unread{Package: pkg, Lines: skipped})
		}

		for index, owner := range found {
			if owner.Flags != 0 {
				owners[index] = append(owners[index], owner)
			}
		}
	}

	return owners, unread, nil
}

// ownerships are the strongest claims pkg makes on each target: an entry for the path itself outranks a link
// target, which outranks a directory above an entry. Flags are 0 where pkg makes none. It also tells how many lines
// of its records it skipped, as they could not be read.
func ownerships(source Source, pkg Package, targets []string) ([]Ownership, int, error) {
	found := claims{pkg: pkg, found: make([]Ownership, len(targets)), targets: targets, settled: 0}

	skipped, err := source.Contents(pkg, func(entry Entry) error {
		if found.add(claimPaths(source.Root(), entry), entry) {
			return errFound
		}

		return nil
	})
	if err != nil && !errors.Is(err, errFound) {
		return nil, 0, err
	}

	return found.found, skipped, nil
}

// claims gathers the strongest claims of a package on each target, entry by entry.
type claims struct {
	pkg     Package
	found   []Ownership
	targets []string
	// settled counts the targets claimed by an entry for the path itself, which no later entry outranks.
	settled int
}

// add takes the claims of entry, whose paths are given, and reports whether every target is settled.
func (c *claims) add(paths entryPaths, entry Entry) bool {
	for index, target := range c.targets {
		current := c.found[index].Flags
		if current != 0 && current&(FlagParent|FlagTarget) == 0 {
			continue
		}

		flags := paths.claim(entry.Type, target)

		switch {
		case flags == 0:
		case flags&(FlagParent|FlagTarget) == 0:
			c.found[index] = Ownership{Package: c.pkg, Entry: entry, Flags: flags}
			c.settled++
		case current == 0 || flags&FlagParent == 0:
			c.found[index] = Ownership{Package: c.pkg, Entry: entry, Flags: flags}
		}
	}

	return c.settled == len(c.targets)
}

// entryPaths are the canonical paths through which an entry can account for a path: the entry as
// recorded and resolved, and the target of a sym entry.
type entryPaths struct {
	raw       string
	canonical string
	linked    string
}

func claimPaths(root *fsroot.Root, entry Entry) entryPaths {
	paths := entryPaths{raw: fsroot.Clean(entry.Path), canonical: entryPath(root, entry), linked: ""}
	if entry.Type == Sym {
		paths.linked = LinkTarget(root, paths.canonical, entry.Target)
	}

	return paths
}

// claim tells how an entry of entryType with these paths accounts for the canonical path target, or 0 when it
// does not. A link accounts for its target, but not for the directories above it, where the package puts nothing.
func (p entryPaths) claim(entryType EntryType, target string) Flags {
	switch {
	case p.raw == target || p.canonical == target:
		return typeFlags(entryType)
	case p.linked == target:
		return FlagTarget
	case fsroot.Within(p.canonical, target):
		return FlagParent
	default:
		return 0
	}
}
