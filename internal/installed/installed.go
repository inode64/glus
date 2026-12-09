// Package installed opens the database of the installed packages of a system, whichever its distribution keeps.
package installed

import (
	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// Database is the database of the installed packages of a system, and its distribution.
type Database struct {
	Source pkgdb.Source
	// Portage is the database of Portage, for what it alone records, such as the merges that stopped; nil on
	// Debian and Ubuntu.
	Portage *vdb.DB
	Release distro.Release
}

// Open opens the database of the installed packages of root: dpkg's on Debian and Ubuntu, Portage's on the rest.
func Open(root *fsroot.Root) (Database, error) {
	opened := Database{Source: nil, Portage: nil, Release: distro.Detect(root)}

	if opened.Release.Family == distro.Debian {
		database, err := dpkg.Open(root)
		if err != nil {
			return opened, err
		}

		opened.Source = database.Source()

		return opened, nil
	}

	database, err := vdb.Open(root)
	if err != nil {
		return opened, err
	}

	opened.Source, opened.Portage = database.Source(), database

	return opened, nil
}
