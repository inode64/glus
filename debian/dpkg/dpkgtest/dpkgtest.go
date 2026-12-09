// Package dpkgtest builds trees with a dpkg database for tests of code that reads them.
package dpkgtest

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// Package is an installed package that Install records.
type Package struct {
	Name         string
	Version      string
	Architecture string
	MultiArch    string
	Status       string
	Depends      string
	// Conffiles are the paths among those of the package that are configuration files.
	Conffiles     []string
	InstalledSize int64
}

// New is a package installed for amd64, of no Multi-Arch, without dependencies or configuration files.
func New(name, version string) Package {
	return Package{
		Name: name, Version: version, Architecture: "amd64", MultiArch: "", Status: "install ok installed",
		Depends: "", Conffiles: nil, InstalledSize: 0,
	}
}

// The files of the database that a tree holds.
const (
	statusFile = dpkg.DatabaseDir + "/" + dpkg.StatusFile
	infoDir    = dpkg.DatabaseDir + "/info"
)

// Install records pkg in the tree at dir: its record in the status file, the list of paths, and the checksums of
// those that are regular files of the tree, which the record holds for configuration files and the md5sums file
// for the rest. Write the files first.
func Install(tb testing.TB, dir string, pkg Package, paths ...string) {
	tb.Helper()

	record := []string{
		"Package: " + pkg.Name, "Status: " + pkg.Status, "Installed-Size: " + strconv.FormatInt(pkg.InstalledSize, 10),
		"Architecture: " + pkg.Architecture, "Version: " + pkg.Version,
	}
	if pkg.MultiArch != "" {
		record = append(record, "Multi-Arch: "+pkg.MultiArch)
	}

	if pkg.Depends != "" {
		record = append(record, "Depends: "+pkg.Depends)
	}

	var sums []string

	if len(pkg.Conffiles) > 0 {
		record = append(record, "Conffiles:")
	}

	for _, name := range paths {
		sum, regular := checksum(tb, dir, name)

		switch {
		case !regular:
		case slices.Contains(pkg.Conffiles, name):
			record = append(record, " "+name+" "+sum)
		default:
			sums = append(sums, sum+"  "+strings.TrimPrefix(name, "/"))
		}
	}

	appendFile(tb, dir, statusFile, strings.Join(record, "\n")+"\n\n")

	info := pkg.Name
	if pkg.MultiArch == "same" {
		info += ":" + pkg.Architecture
	}

	vdbtest.File(tb, dir, path.Join(infoDir, info+".list"), strings.Join(append([]string{"/."}, paths...), "\n")+"\n")

	// dpkg rewrites the list of a package that it removed with what it left, and deletes its checksums.
	if strings.Fields(pkg.Status)[2] == dpkg.ConfigFiles {
		return
	}

	vdbtest.File(tb, dir, path.Join(infoDir, info+".md5sums"), strings.Join(sums, "\n")+"\n")
}

// Divert records that by diverts the files that packages install at from to to.
func Divert(tb testing.TB, dir, from, to, by string) {
	tb.Helper()

	appendFile(tb, dir, path.Join(dpkg.DatabaseDir, "diversions"), from+"\n"+to+"\n"+by+"\n")
}

// checksum is the MD5 checksum of the file name in the tree at dir, and whether it is a regular file.
func checksum(tb testing.TB, dir, name string) (string, bool) {
	tb.Helper()

	root := vdbtest.Root(tb, dir)

	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}

	sum, err := pkgdb.MD5(root, name)
	if err != nil {
		tb.Fatal(err)
	}

	return sum, true
}

// appendFile adds content at the end of the file name in the tree at dir, which it creates if needed.
func appendFile(tb testing.TB, dir, name, content string) {
	tb.Helper()

	old, err := vdbtest.Root(tb, dir).ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		tb.Fatal(err)
	}

	vdbtest.File(tb, dir, name, string(old)+content)
}
