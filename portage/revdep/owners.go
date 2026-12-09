package revdep

import (
	"context"
	"fmt"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// Owners are the installed packages that record each of files, spelled like pkgdb.Canonical, as a regular file; the
// files that no package records have none.
func Owners(ctx context.Context, root *fsroot.Root, database *vdb.DB, files []string) (map[string][]vdb.Package,
	error,
) {
	wanted := make(map[string]struct{}, len(files))
	for _, name := range files {
		wanted[name] = struct{}{}
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, fmt.Errorf("find the owners of the broken files: %w", err)
	}

	owners := map[string][]vdb.Package{}

	for _, pkg := range packages {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find the owners of the broken files: %w", err)
		}

		_, err = database.Contents(pkg, func(entry pkgdb.Entry) error {
			if entry.Type != pkgdb.Obj {
				return nil
			}

			name := pkgdb.Canonical(root, entry.Path)
			if _, broken := wanted[name]; broken {
				owners[name] = append(owners[name], pkg)
			}

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("find the owners of the broken files: %w", err)
		}
	}

	return owners, nil
}
