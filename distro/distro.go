// Package distro tells which distribution a tree holds, from its os-release file, and what follows from it for
// glus: the package manager that keeps it, and where glus reads its configuration.
package distro

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb"
)

// Family is the kind of distribution, by its package manager.
type Family uint8

// Families of distributions. A tree whose family glus cannot tell is taken for Gentoo's, which glus served alone
// before it knew others.
const (
	Unknown Family = iota
	Gentoo
	Debian
)

const (
	// maxOSRelease bounds the os-release file, a few lines long.
	maxOSRelease = 64 << 10
)

// Release describes the distribution of a tree.
type Release struct {
	// ID is the lower-case name of the distribution, such as "debian" or "ubuntu", or empty.
	ID string
	// VersionID is its version, such as "13" or "24.04", or empty for a rolling one.
	VersionID string
	// Codename is the code name of the version, such as "trixie" or "noble", or empty.
	Codename string
	// PrettyName names the distribution and its version for people.
	PrettyName string
	// Like are the distributions it derives from, closest first, as ID_LIKE lists them.
	Like   []string
	Family Family
}

// String names the family.
func (f Family) String() string {
	switch f {
	case Gentoo:
		return "Gentoo"
	case Debian:
		return "Debian"
	case Unknown:
		return "unknown"
	default:
		return "unknown"
	}
}

// Detect reads the os-release file of root. Without one, or with one of a distribution it does not know, it
// tells the family by the database of installed packages that the tree holds.
func Detect(root *fsroot.Root) Release {
	release := Release{ID: "", VersionID: "", Codename: "", PrettyName: "", Like: nil, Family: Unknown}

	// os-release(5) puts the file in /etc, or in /usr/lib where /etc has none.
	for _, name := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		content, err := root.ReadFileLimit(name, maxOSRelease)
		if err == nil {
			release = Parse(string(content))

			break
		}
	}

	if release.Family == Unknown {
		release.Family = byDatabase(root)
	}

	return release
}

// DetectDir is the distribution of the tree at dir. A tree that cannot be read tells nothing, as an empty os-release
// does: its family is Unknown, which the commands take for Gentoo, and they tell why when they read the tree.
func DetectDir(dir string) Release {
	root, err := fsroot.New(dir)
	if err != nil {
		return Parse("")
	}

	return Detect(root)
}

// Parse reads the content of an os-release file.
func Parse(content string) Release {
	values := map[string]string{}

	for line := range strings.SplitSeq(content, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found || strings.HasPrefix(key, "#") {
			continue
		}

		values[key] = unquote(value)
	}

	release := Release{
		ID:         values["ID"],
		VersionID:  values["VERSION_ID"],
		Codename:   values["VERSION_CODENAME"],
		PrettyName: values["PRETTY_NAME"],
		Like:       strings.Fields(values["ID_LIKE"]),
		Family:     Unknown,
	}

	switch {
	case release.Is("gentoo"):
		release.Family = Gentoo
	case release.Is("debian") || release.Is("ubuntu"):
		release.Family = Debian
	}

	return release
}

// Is tells whether the distribution is id, or derives from it.
func (r Release) Is(id string) bool {
	return r.ID == id || slices.Contains(r.Like, id)
}

// Matches tells whether name, an ID of os-release, names the distribution, as Is does, or its family: "debian" holds
// too where ID_LIKE names Ubuntu alone, as on elementary OS. A tree whose os-release file names none is taken for the
// one of its family: "debian" for Debian's, and "gentoo" for Gentoo's and for one that glus cannot tell.
func (r Release) Matches(name string) bool {
	switch {
	case r.ID != "":
		return r.Is(name) || name == "debian" && r.Family == Debian
	case r.Family == Debian:
		return name == "debian"
	default:
		return name == "gentoo"
	}
}

// ConfigDir is the directory of glus's configuration: Portage's own on Gentoo, where glus began, and /etc/glus
// elsewhere.
func (r Release) ConfigDir() string {
	if r.Family == Debian {
		return "/etc/glus"
	}

	return "/etc/portage"
}

// unquote takes the value of an os-release line as a shell would: within double quotes, a backslash escapes the
// next character; within single quotes, nothing is escaped.
func unquote(value string) string {
	if len(value) < 2 || value[0] != value[len(value)-1] || (value[0] != '"' && value[0] != '\'') {
		return value
	}

	inner := value[1 : len(value)-1]
	if value[0] == '\'' {
		return inner
	}

	unquoted := make([]byte, 0, len(inner))
	escaped := false

	// The backslash is a byte of its own in UTF-8, so the bytes of other characters pass through untouched.
	for index := range len(inner) {
		if inner[index] == '\\' && !escaped {
			escaped = true

			continue
		}

		escaped = false

		unquoted = append(unquoted, inner[index])
	}

	return string(unquoted)
}

// byDatabase tells the family by the database of installed packages that root holds.
func byDatabase(root *fsroot.Root) Family {
	switch {
	case exists(root, vdb.DatabaseDir):
		return Gentoo
	case exists(root, path.Join(dpkg.DatabaseDir, dpkg.StatusFile)):
		return Debian
	default:
		return Unknown
	}
}

func exists(root *fsroot.Root, name string) bool {
	_, err := root.Lstat(name)

	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

// Container tells whether root runs in a container, which has no kernel and no /boot of its own: systemd and the
// container managers leave a mark in it.
func Container(root *fsroot.Root) bool {
	for _, mark := range []string{"/run/systemd/container", "/run/.containerenv", "/.dockerenv"} {
		_, err := root.Lstat(mark)
		if err == nil {
			return true
		}
	}

	return false
}
