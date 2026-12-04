// Package portagetest builds Gentoo systems for tests of code that reads Portage's configuration and repositories:
// make.conf, repos.conf, a profile, ebuild repositories with their metadata cache, and installed packages.
package portagetest

import (
	"crypto/md5" //nolint:gosec // The metadata cache identifies ebuilds by MD5, as Portage does.
	"encoding/hex"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	// Main is the name of the main repository of a new tree.
	Main = "gentoo"
	// MainLocation is where the main repository lives.
	MainLocation = "/var/db/repos/gentoo"
	// Profile is the profile make.profile points to, below the main repository's profiles.
	Profile = "default/linux/amd64"
	// StaleDigest is a cache digest that matches no ebuild.
	StaleDigest = "00000000000000000000000000000000"
	reposConf   = "/etc/portage/repos.conf/glus-test.conf"
	makeProfile = "/etc/portage/make.profile"
)

// Tree is a Gentoo system in a temporary directory.
type Tree struct {
	tb    testing.TB
	repos map[string]string
	// Dir is the directory that holds the tree.
	Dir string
}

// New builds a system for amd64 with the main repository, whose profile accepts stable keywords and the licenses
// of the FREE group.
func New(tb testing.TB) *Tree {
	tb.Helper()

	tree := &Tree{tb: tb, Dir: tb.TempDir(), repos: map[string]string{}}
	tree.File("/usr/share/portage/config/make.globals", "ACCEPT_PROPERTIES=\"*\"\n")
	tree.File("/usr/share/portage/config/repos.conf", "[DEFAULT]\nmain-repo = "+Main+"\n\n["+Main+"]\nlocation = "+
		MainLocation+"\n")
	tree.addRepo(Main, MainLocation, "masters =\nprofile-formats = portage-2 profile-set\n")

	profiles := path.Join(MainLocation, "profiles")
	tree.File(path.Join(profiles, "license_groups"), "FREE GPL-2 MIT\n")
	tree.File(path.Join(profiles, "base", "make.defaults"), "ACCEPT_LICENSE=\"-* @FREE\"\n")
	tree.File(path.Join(profiles, Profile, "parent"), "../../../base\n")
	tree.File(path.Join(profiles, Profile, "make.defaults"), "ARCH=\"amd64\"\nACCEPT_KEYWORDS=\"${ARCH}\"\n")
	vdbtest.Link(tb, tree.Dir, makeProfile, "../.."+path.Join(profiles, Profile))
	vdbtest.Dir(tb, tree.Dir, vdb.DatabaseDir)

	return tree
}

// Repo adds a repository at location with the given masters, which repos.conf lists after the others.
func (t *Tree) Repo(name, location string, masters ...string) {
	t.tb.Helper()

	t.addRepo(name, location, "masters = "+strings.Join(masters, " ")+"\n")
	t.appendFile(reposConf, "["+name+"]\nlocation = "+location+"\n\n")
}

// Ebuild adds the ebuild of cpv to a repository, with a metadata cache entry that holds vars, such as SLOT and
// KEYWORDS; SLOT defaults to 0 and EAPI to 8. A "_md5_" var replaces the digest of the ebuild, and a nil vars
// leaves the cache entry out.
func (t *Tree) Ebuild(repoName, cpv string, vars map[string]string) {
	t.tb.Helper()

	location, found := t.repos[repoName]
	if !found {
		t.tb.Fatalf("no repository %s", repoName)
	}

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		t.tb.Fatal(err)
	}

	content := "# " + cpv + "::" + repoName + "\nEAPI=8\n"
	t.File(path.Join(location, parsed.Category, parsed.Name, parsed.PF()+".ebuild"), content)

	if vars == nil {
		return
	}

	sum := md5.Sum([]byte(content)) //nolint:gosec // See the import.
	entry := map[string]string{"SLOT": "0", "EAPI": "8", "_md5_": hex.EncodeToString(sum[:])}
	maps.Copy(entry, vars)

	t.File(path.Join(location, "metadata", "md5-cache", parsed.Category, parsed.PF()), keyValues(entry))
}

// Installed records cpv as installed from the main repository, with its SLOT and other vars of the installed
// package database, such as RDEPEND, USE or repository.
func (t *Tree) Installed(cpv, slot string, vars map[string]string) {
	t.tb.Helper()

	vdbtest.Install(t.tb, t.Dir, cpv, slot)

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		t.tb.Fatal(err)
	}

	for name, value := range vars {
		t.File(path.Join(vdb.DatabaseDir, parsed.Category, parsed.PF(), name), value+"\n")
	}
}

// SetProfile points make.profile at dir, a directory of the tree.
func (t *Tree) SetProfile(dir string) {
	t.tb.Helper()

	err := os.Remove(filepath.Join(t.Dir, makeProfile))
	if err != nil {
		t.tb.Fatal(err)
	}

	vdbtest.Link(t.tb, t.Dir, makeProfile, dir)
}

// File writes a file of the tree.
func (t *Tree) File(name, content string) {
	t.tb.Helper()
	vdbtest.File(t.tb, t.Dir, name, content)
}

// Root opens the tree.
func (t *Tree) Root() *fsroot.Root {
	t.tb.Helper()

	root, err := fsroot.New(t.Dir)
	if err != nil {
		t.tb.Fatal(err)
	}

	return root
}

func (t *Tree) addRepo(name, location, layout string) {
	t.tb.Helper()

	t.repos[name] = location
	t.File(path.Join(location, "profiles", "repo_name"), name+"\n")
	t.File(path.Join(location, "metadata", "layout.conf"), layout)
}

func (t *Tree) appendFile(name, content string) {
	t.tb.Helper()

	old, err := t.Root().ReadFile(name)
	if err != nil {
		old = nil
	}

	t.File(name, string(old)+content)
}

func keyValues(vars map[string]string) string {
	lines := make([]string, 0, len(vars))
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		lines = append(lines, name+"="+vars[name]+"\n")
	}

	return strings.Join(lines, "")
}
