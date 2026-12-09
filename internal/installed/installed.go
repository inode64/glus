// Package installed opens the database of the installed packages of a system, whichever its distribution keeps.
package installed

import (
	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// Database is the database of the installed packages of a system, and the family of its distribution.
type Database struct {
	Source pkgdb.Source
	Family distro.Family
}

// Open opens the database of the installed packages of root: dpkg's on Debian and Ubuntu, Portage's on the rest.
func Open(root *fsroot.Root) (Database, error) {
	family := distro.Detect(root).Family
	if family == distro.Debian {
		database, err := dpkg.Open(root)
		if err != nil {
			return Database{Source: nil, Family: family}, err
		}

		return Database{Source: database.Source(), Family: family}, nil
	}

	database, err := vdb.Open(root)
	if err != nil {
		return Database{Source: nil, Family: family}, err
	}

	return Database{Source: database.Source(), Family: family}, nil
}
