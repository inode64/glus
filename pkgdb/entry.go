// Package pkgdb reads what a package manager records of the installed packages, whichever it is: the paths each
// package installed, which package records a path, and whether the tree still holds them as recorded. Portage's
// database and dpkg's are sources of it.
package pkgdb

// EntryType is the kind of path that a package records.
type EntryType uint8

// Entry types, as Portage's CONTENTS spells them.
const (
	Dir EntryType = iota + 1
	Obj
	Sym
	Dev
	Fif
)

// Entry is a path that a package records. Paths are bytes as the package manager recorded them, which need not be
// UTF-8.
type Entry struct {
	Path string
	// Target is the target of a symbolic link as recorded.
	Target string
	// MD5 is the checksum of a regular file, or empty when the package manager records none.
	MD5 string
	// MTime is the modification time of a regular file or a symbolic link, in seconds.
	MTime int64
	Type  EntryType
}

// String is the keyword of the entry type.
func (t EntryType) String() string {
	keyword, _ := t.names()

	return keyword
}

// Kind names the kind of file that the entry type records, such as "a directory".
func (t EntryType) Kind() string {
	_, kind := t.names()

	return kind
}

// names are the keyword of the entry type and the kind of file that it records.
func (t EntryType) names() (string, string) {
	switch t {
	case Dir:
		return "dir", "a directory"
	case Obj:
		return "obj", "a file"
	case Sym:
		return "sym", "a symbolic link"
	case Dev:
		return "dev", "a device"
	case Fif:
		return "fif", "a FIFO"
	default:
		return "unknown", "an unknown kind of file"
	}
}
