package vdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/inode64/glus/fsroot"
)

// errFound stops reading a package's CONTENTS once it names the path.
var errFound = errors.New("found")

// Ownership is one package's claim on a path, with the entry that makes it.
type Ownership struct {
	Package Package
	Entry   Entry
	Flags   Flags
}

// FindOwners reads every CONTENTS file to tell exactly which packages record target, spelled like Canonical,
// and through which entry. It is slow, but unlike an Index it cannot be fooled by a hash collision.
func FindOwners(ctx context.Context, database *DB, target string) ([]Ownership, error) {
	target = fsroot.Clean(target)

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, err
	}

	var owners []Ownership

	for _, pkg := range packages {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find owners of %s: %w", target, err)
		}

		owner, err := database.ownership(pkg, target)
		if err != nil {
			return nil, err
		}

		if owner.Flags != 0 {
			owners = append(owners, owner)
		}
	}

	return owners, nil
}

// ownership is the strongest claim pkg makes on target: an entry for the path itself outranks a link target,
// which outranks a directory above an entry. Flags are 0 when pkg makes none.
func (db *DB) ownership(pkg Package, target string) (Ownership, error) {
	var found Ownership

	_, err := db.Contents(pkg, func(entry Entry) error {
		flags := claim(db.root, entry, target)
		if flags == 0 {
			return nil
		}

		if found.Flags == 0 || flags&FlagParent == 0 {
			found = Ownership{Package: pkg, Entry: entry, Flags: flags}
		}

		if flags&(FlagParent|FlagTarget) == 0 {
			return errFound
		}

		return nil
	})
	if err != nil && !errors.Is(err, errFound) {
		return Ownership{}, err
	}

	return found, nil
}

// claim tells how entry accounts for the canonical path target, or 0 when it does not.
func claim(root *fsroot.Root, entry Entry, target string) Flags {
	raw := fsroot.Clean(entry.Path)
	canonical := entryPath(root, entry)

	linked := ""
	if entry.Type == Sym {
		linked = LinkTarget(root, canonical, entry.Target)
	}

	switch {
	case raw == target || canonical == target:
		return typeFlags(entry.Type)
	case linked == target:
		return FlagTarget
	case fsroot.Within(canonical, target) || (linked != "" && fsroot.Within(linked, target)):
		return FlagParent
	default:
		return 0
	}
}
