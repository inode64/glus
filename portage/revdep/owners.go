package revdep

import (
	"context"
	"fmt"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// Owners lists each installed package that records a regular file once per canonical path. An incomplete
// CONTENTS file may hide another owner, so the caller cannot rely on a partial list.
func Owners(ctx context.Context, root *fsroot.Root, database *vdb.DB, files []string) (map[string][]vdb.Package,
	error,
) {
	// A package can record the same file through two paths after a directory merge.
	lastOwner := make(map[string]int, len(files))
	for _, name := range files {
		lastOwner[name] = -1
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, fmt.Errorf("find the owners of the broken files: %w", err)
	}

	owners := map[string][]vdb.Package{}

	for index, pkg := range packages {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find the owners of the broken files: %w", err)
		}

		skipped, err := database.Contents(pkg, func(entry pkgdb.Entry) error {
			if entry.Type != pkgdb.Obj {
				return nil
			}

			name := pkgdb.Canonical(root, entry.Path)
			if last, broken := lastOwner[name]; broken && last != index {
				owners[name] = append(owners[name], pkg)
				lastOwner[name] = index
			}

			return nil
		})
		switch {
		case err != nil:
			return nil, fmt.Errorf("find the owners of the broken files: %w", err)
		case skipped > 0 && len(files) > 0:
			return nil, fmt.Errorf("find the owners of the broken files: %s: %w", pkg.CPV.String(), vdb.ErrMalformed)
		}
	}

	return owners, nil
}
