package eclean_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/eclean"
	"github.com/inode64/glus/portage/eclean/ecleantest"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	srcURI     = "SRC_URI"
	buildTime  = "BUILD_TIME"
	category   = "CATEGORY"
	properties = "PROPERTIES"
	appMisc    = "app-misc"
	// goneVersion is the PF of a package that is not installed.
	goneVersion = "gone-1"
	devUtil     = "dev-util"
	distdir     = "/var/cache/distfiles"
	pkgdir      = "/var/cache/binpkgs"
	// exclusions keep a package, a category but for one of its packages, and the distfiles named like oldname.
	exclusions = "# kept\napp-misc/kept\ndev-util/*\n!dev-util/spare\n^oldname\n"
)

// system is a tree with installed packages, ebuilds of them and of others, and the settings of the cleaning.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "DISTDIR=\""+distdir+"\"\nPKGDIR=\""+pkgdir+"\"\n")
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{
		srcURI: "https://example.org/foo-1.tar.gz doc? ( https://example.org/doc.pdf -> foo-1-doc.pdf )",
	})
	tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{srcURI: "https://example.org/foo-2.tar.gz"})
	tree.Ebuild(portagetest.Main, "app-misc/kept-2", map[string]string{srcURI: "mirror://example/kept-2.zip"})
	tree.Ebuild(portagetest.Main, "dev-util/tool-3", map[string]string{srcURI: "https://example.org/tool-3.tgz"})
	tree.Ebuild(portagetest.Main, "dev-util/spare-1", map[string]string{srcURI: "https://example.org/spare-1.tar"})
	tree.Installed("app-misc/foo-1", "0", map[string]string{buildTime: "100"})
	// A live package that no repository has any more: its environment tells what it fetched, and its checkout.
	tree.Installed("app-misc/gone-9999", "0", map[string]string{properties: "live test_network"})
	vdbtest.Environment(t, tree.Dir, "app-misc/gone-9999")

	return tree
}

func open(t *testing.T, tree *portagetest.Tree) *eclean.System {
	t.Helper()

	sys, err := eclean.Open(t.Context(), tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	return sys
}

func describe(files []eclean.File) []string {
	described := make([]string, 0, len(files))
	for _, file := range files {
		described = append(described, fmt.Sprintf("%s %d %t", file.Path(), file.Size, file.Directory))
	}

	return described
}

func TestDistfilesAreThoseThatNothingFetches(t *testing.T) {
	t.Parallel()

	tree := system(t)
	for _, name := range []string{
		"foo-1.tar.gz", "foo-1-doc.pdf", "foo-2.tar.gz", "gone-1.tar.gz", "gone-manual-1.pdf", "kept-2.zip",
		"kept-0.9.zip", "tool-3.tgz", "spare-1.tar", "oldname-1.0.tar.gz", "sub/file",
		"git3-src/example_live.git/HEAD", "git3-src/old.git/HEAD", "git3-src/old.git/objects/pack",
	} {
		tree.File(path.Join(distdir, name), "12345")
	}

	vdbtest.Link(t, tree.Dir, path.Join(distdir, "link.tar.gz"), "foo-2.tar.gz")

	files, err := open(t, tree).Distfiles(t.Context(), eclean.ParseExclusions(exclusions))
	if err != nil {
		t.Fatal(err)
	}

	// Its category keeps dev-util/spare but for "!": eclean keeps spare-1.tar all the same, as it looks like a
	// distfile of a package of the category. kept-0.9.zip looks like one of app-misc/kept, which nothing fetches.
	want := []string{distdir + "/foo-2.tar.gz 5 false", distdir + "/git3-src/old.git 10 true"}
	if got := describe(files); !slices.Equal(got, want) {
		t.Errorf("Distfiles() = %q; want %q", got, want)
	}
}

// unneededDistfiles writes names in DISTDIR, a byte each, and tells those that the cleaning removes with exclusions.
func unneededDistfiles(t *testing.T, tree *portagetest.Tree, exclusions string, names ...string) []string {
	t.Helper()

	for _, name := range names {
		tree.File(path.Join(distdir, name), "1")
	}

	files, err := open(t, tree).Distfiles(t.Context(), eclean.ParseExclusions(exclusions))
	if err != nil {
		t.Fatal(err)
	}

	unneeded := make([]string, 0, len(files))
	for _, file := range files {
		unneeded = append(unneeded, file.Name)
	}

	return unneeded
}

func TestDistfilesWithoutExclusionsKeepOnlyWhatIsFetched(t *testing.T) {
	t.Parallel()

	got := unneededDistfiles(t, system(t), "", "foo-1.tar.gz", "kept-2.zip", "oldname-1.0.tar.gz")
	if want := []string{"kept-2.zip", "oldname-1.0.tar.gz"}; !slices.Equal(got, want) {
		t.Errorf("Distfiles() = %q; want %q", got, want)
	}
}

func TestDistfilesKeepThoseOfAnEnvironmentThatBashEscapes(t *testing.T) {
	t.Parallel()

	// No repository has the installed version any more: its environment alone tells what it fetched.
	tree := system(t)
	tree.Installed("app-misc/quoted-1", "0", nil)
	vdbtest.QuotedEnvironment(t, tree.Dir, "app-misc/quoted-1")

	got := unneededDistfiles(t, tree, "", "plain-1.tar.gz", "it's-1.tar.gz", "other-1.tar.gz")
	if want := []string{"other-1.tar.gz"}; !slices.Equal(got, want) {
		t.Errorf("Distfiles() = %q; want %q", got, want)
	}
}

func TestDistfilesKeepTheCheckoutsOfLivePackages(t *testing.T) {
	t.Parallel()

	// Portage resolves the links of DISTDIR before it tells it to the ebuild, which records the checkouts there.
	tree := system(t)
	tree.File("/etc/portage/make.conf", "DISTDIR=\"/usr/portage/distfiles/\"\n")
	vdbtest.Dir(t, tree.Dir, distdir)
	vdbtest.Link(t, tree.Dir, "/usr/portage/distfiles", distdir)
	tree.Installed("app-misc/quoted-9999", "0", map[string]string{properties: "live"})
	vdbtest.QuotedEnvironment(t, tree.Dir, "app-misc/quoted-9999")

	got := unneededDistfiles(t, tree, "", "git3-src/example_live.git/HEAD", "git3-src/?p=a.git/HEAD",
		"git3-src/~me_$b.git/HEAD", "git3-src/old.git/HEAD")
	if want := []string{"git3-src/old.git"}; !slices.Equal(got, want) {
		t.Errorf("Distfiles() = %q; want %q", got, want)
	}
}

func TestTheCleaningNeedsItsDirectories(t *testing.T) {
	t.Parallel()

	for _, conf := range []string{"", "DISTDIR=\"/\"\nPKGDIR=\"binpkgs\"\n"} {
		tree := portagetest.New(t)
		tree.File("/etc/portage/make.conf", conf)
		tree.File("/stray.tar.gz", "1")
		sys := open(t, tree)

		files, err := sys.Distfiles(t.Context(), eclean.ParseExclusions(""))
		if err == nil || !strings.Contains(err.Error(), "DISTDIR names no directory") {
			t.Errorf("%q: Distfiles() = %q, %v", conf, describe(files), err)
		}

		files, _, err = sys.Packages(t.Context(), eclean.ParseExclusions(""))
		if err == nil || !strings.Contains(err.Error(), "PKGDIR names no directory") {
			t.Errorf("%q: Packages() = %q, %v", conf, describe(files), err)
		}
	}
}

func TestDistfilesWithoutDistdirAreNone(t *testing.T) {
	t.Parallel()

	files, err := open(t, system(t)).Distfiles(t.Context(), eclean.ParseExclusions(""))
	if err != nil || len(files) != 0 {
		t.Errorf("Distfiles() = %q, %v; want none", describe(files), err)
	}
}

// binpkg writes a binary package at name below PKGDIR, last changed at mtime.
func binpkg(t *testing.T, tree *portagetest.Tree, name string, content []byte, mtime int64) {
	t.Helper()

	tree.File(path.Join(pkgdir, name), string(content))

	when := time.Unix(mtime, 0)

	err := os.Chtimes(filepath.Join(tree.Dir, pkgdir, name), when, when)
	if err != nil {
		t.Fatal(err)
	}
}

// indexEntry is the entry of the index of PKGDIR for a package of size bytes, changed at mtime.
func indexEntry(cpv, name, built string, size int, mtime int64) string {
	return "BUILD_TIME: " + built + "\nCPV: " + cpv + "\nMTIME: " + strconv.FormatInt(mtime, 10) + "\nPATH: " +
		name + "\nSIZE: " + strconv.Itoa(size) + "\n"
}

func TestPackagesAreThoseThatAreNotTheInstalledBuild(t *testing.T) {
	t.Parallel()

	tree := system(t)
	installed := ecleantest.Xpak(map[string]string{category: appMisc, "PF": "foo-1", buildTime: "100"})
	other := ecleantest.Xpak(map[string]string{
		category: appMisc, "PF": "foo-1", buildTime: "50", "BUILD_ID": "2",
	})

	binpkg(t, tree, "app-misc/foo-1.tbz2", installed, 1000)
	binpkg(t, tree, "app-misc/foo/foo-1-2.xpak", other, 1000)
	tree.File("/usr/lib/debug/.tarball/app-misc/foo/foo-1-2-debug.tar.xz", "debug")
	binpkg(t, tree, "app-misc/kept-1.tbz2", ecleantest.Xpak(map[string]string{category: appMisc, "PF": "kept-1"}),
		1000)
	binpkg(t, tree, "dev-util/tool-3.tbz2", ecleantest.Xpak(map[string]string{category: devUtil, "PF": "tool-3"}),
		1000)
	binpkg(t, tree, "dev-util/spare-1.tbz2",
		ecleantest.Xpak(map[string]string{category: devUtil, "PF": "spare-1"}), 1000)
	// The index describes what is not in the xpak format: Portage trusts it for a file of that size and time.
	binpkg(t, tree, "app-misc/old-1.tbz2", []byte("trusted"), 2000)
	binpkg(t, tree, "app-misc/stale-1.tbz2", []byte("broken"), 2000)
	binpkg(t, tree, "app-misc/new/new-1-1.gpkg.tar", []byte("compressed metadata"), 2000)
	tree.File(path.Join(pkgdir, "Packages"), "PACKAGES: 2\nVERSION: 0\n\n"+
		indexEntry("app-misc/old-1", "app-misc/old-1.tbz2", "1", len("trusted"), 2000)+"\n"+
		indexEntry("app-misc/stale-1", "app-misc/stale-1.tbz2", "1", len("other size"), 2000))

	files, warnings, err := open(t, tree).Packages(t.Context(), eclean.ParseExclusions(exclusions))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		pkgdir + "/app-misc/foo/foo-1-2.xpak " + strconv.Itoa(len(other)) + " false",
		"/usr/lib/debug/.tarball/app-misc/foo/foo-1-2-debug.tar.xz 5 false",
		pkgdir + "/app-misc/old-1.tbz2 7 false",
		pkgdir + "/app-misc/stale-1.tbz2 6 false",
		pkgdir + "/dev-util/spare-1.tbz2 " + strconv.Itoa(len(ecleantest.Xpak(map[string]string{
			category: devUtil, "PF": "spare-1",
		}))) + " false",
	}
	if got := describe(files); !slices.Equal(got, want) {
		t.Errorf("Packages() =\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The package of each file, as an exclusion file names it: none for a file that is not a valid binary package.
	packages := make([]string, 0, len(files))
	for _, file := range files {
		packages = append(packages, file.Package)
	}

	foo := appMisc + "/foo"
	if want := []string{foo, foo, appMisc + "/old", "", devUtil + "/spare"}; !slices.Equal(packages, want) {
		t.Errorf("packages %q; want %q", packages, want)
	}

	wantWarnings := []string{
		pkgdir + "/app-misc/new/new-1-1.gpkg.tar kept: the index does not describe it; emaint binhost --fix adds it",
		pkgdir + "/app-misc/stale-1.tbz2 is not a valid binary package: no metadata in the xpak format",
	}
	if !slices.Equal(warnings, wantWarnings) {
		t.Errorf("Packages() warnings = %q; want %q", warnings, wantWarnings)
	}
}

func TestPackagesLeaveANestedTree(t *testing.T) {
	t.Parallel()

	// The tree of another binary host, copied with its index: Portage indexes none of its packages, nor eclean.
	tree := system(t)
	tree.File(path.Join(pkgdir, "old-host", "Packages"), "PACKAGES: 1\nVERSION: 0\n")
	binpkg(t, tree, "old-host/app-misc/gone-1.tbz2",
		ecleantest.Xpak(map[string]string{category: appMisc, "PF": goneVersion}), 1000)
	loose := ecleantest.Xpak(map[string]string{category: devUtil, "PF": "loose-1"})
	binpkg(t, tree, "dev-util/loose-1.tbz2", loose, 1000)

	files, warnings, err := open(t, tree).Packages(t.Context(), eclean.ParseExclusions(""))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{pkgdir + "/dev-util/loose-1.tbz2 " + strconv.Itoa(len(loose)) + " false"}
	if got := describe(files); !slices.Equal(got, want) {
		t.Errorf("Packages() =\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	wantWarnings := []string{pkgdir + "/old-host kept: a tree with its own index, as another binary host copied here"}
	if !slices.Equal(warnings, wantWarnings) {
		t.Errorf("Packages() warnings = %q; want %q", warnings, wantWarnings)
	}
}

func TestPackagesLeaveAPackageWherePortageDoesNotLookForIt(t *testing.T) {
	t.Parallel()

	// Without an entry of the index, Portage indexes a binary package in the directory of its category, or of old
	// in All, under the name of its version; or in that of its package with a build id.
	tree := system(t)
	gone := ecleantest.Xpak(map[string]string{category: appMisc, "PF": goneVersion})

	for _, name := range []string{"app-misc/gone-1.tbz2", "All/gone-1.tbz2", "app-misc/gone/gone-1-2.xpak"} {
		binpkg(t, tree, name, gone, 1000)
	}

	misplaced := []string{
		"backup/app-misc/gone-1.tbz2",
		"gone-1.tbz2",
		"app-misc/other-1.tbz2",
		"app-misc/gone-1-2.xpak",
	}
	for _, name := range misplaced {
		binpkg(t, tree, name, gone, 1000)
	}

	files, warnings, err := open(t, tree).Packages(t.Context(), eclean.ParseExclusions(""))
	if err != nil {
		t.Fatal(err)
	}

	size := " " + strconv.Itoa(len(gone)) + " false"
	want := []string{
		pkgdir + "/All/gone-1.tbz2" + size, pkgdir + "/app-misc/gone-1.tbz2" + size,
		pkgdir + "/app-misc/gone/gone-1-2.xpak" + size,
	}

	if got := describe(files); !slices.Equal(got, want) {
		t.Errorf("Packages() =\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	slices.Sort(misplaced)

	wantWarnings := make([]string, 0, len(misplaced))
	for _, name := range misplaced {
		wantWarnings = append(wantWarnings, pkgdir+"/"+name+" kept: the index does not describe it, and Portage "+
			"does not index it there, outside the directory of its category or under another name than its version")
	}

	if !slices.Equal(warnings, wantWarnings) {
		t.Errorf("Packages() warnings =\n%s\nwant\n%s", strings.Join(warnings, "\n"), strings.Join(wantWarnings, "\n"))
	}
}

func TestRemoveTakesTheEmptyDirectoryOfAPackageToo(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(path.Join(pkgdir, "app-misc/foo/foo-1-1.xpak"), "1")
	tree.File(path.Join(pkgdir, "app-misc/foo/foo-1-2.xpak"), "2")
	tree.File(path.Join(distdir, "git3-src/old.git/objects/pack"), "pack")

	sys := open(t, tree)
	for _, file := range []eclean.File{
		{Base: pkgdir, Name: "app-misc/foo/foo-1-1.xpak", Package: appMisc + "/foo", Size: 1, Directory: false},
		{Base: distdir, Name: "git3-src/old.git", Package: "", Size: 4, Directory: true},
	} {
		err := sys.Remove(file)
		if err != nil {
			t.Fatal(err)
		}
	}

	assertExists(t, tree.Root(), path.Join(pkgdir, "app-misc/foo/foo-1-2.xpak"), true)
	assertExists(t, tree.Root(), path.Join(pkgdir, "app-misc/foo/foo-1-1.xpak"), false)
	assertExists(t, tree.Root(), path.Join(distdir, "git3-src/old.git"), false)
	assertExists(t, tree.Root(), path.Join(distdir, "git3-src"), true)

	err := sys.Remove(eclean.File{
		Base: pkgdir, Name: "app-misc/foo/foo-1-2.xpak", Package: appMisc + "/foo", Size: 1, Directory: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	assertExists(t, tree.Root(), path.Join(pkgdir, "app-misc/foo"), false)
	assertExists(t, tree.Root(), path.Join(pkgdir, appMisc), true)
}

func TestRemoveLeavesADirectoryThatItCannotRemove(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root removes any directory")
	}

	tree := system(t)
	name := "app-misc/gone/gone-1-1.xpak"
	tree.File(path.Join(pkgdir, name), "1")

	// Nothing can be removed from the directory of the category.
	parent := filepath.Join(tree.Dir, pkgdir, appMisc)
	chmod(t, parent, 0o500)
	t.Cleanup(func() { chmod(t, parent, 0o700) })

	err := open(t, tree).Remove(eclean.File{
		Base: pkgdir, Name: name, Package: appMisc + "/gone", Size: 1, Directory: false,
	})
	if err != nil {
		t.Errorf("the file is gone, and Remove() = %v", err)
	}

	assertExists(t, tree.Root(), path.Join(pkgdir, name), false)
}

func chmod(t *testing.T, name string, mode os.FileMode) {
	t.Helper()

	err := os.Chmod(name, mode)
	if err != nil {
		t.Fatal(err)
	}
}

func assertExists(t *testing.T, root *fsroot.Root, name string, want bool) {
	t.Helper()

	_, err := root.Lstat(name)
	if exists := err == nil; exists != want {
		t.Errorf("%s exists: %t; want %t", name, exists, want)
	}
}

func TestExclusionsKeepPackagesAndCategories(t *testing.T) {
	t.Parallel()

	excl := eclean.ParseExclusions(exclusions + "dev-libs/libsigc++\nsys-apps\n")
	for cp, want := range map[string]bool{
		"app-misc/kept": true, "app-misc/foo": false, "dev-util/tool": true, "dev-util/spare": false,
		"dev-libs/libsigc++": true, "sys-apps/portage": true, "oldname/x": false,
	} {
		if got := excl.Keeps(cp); got != want {
			t.Errorf("Keeps(%q) = %t; want %t", cp, got, want)
		}
	}
}

func TestExclusionsKeepTheCategoriesWithoutADash(t *testing.T) {
	t.Parallel()

	const jdk = "virtual/jdk"

	for text, want := range map[string]bool{
		"virtual\n": true, "virtual/*\n": true, "virtual\n!" + jdk + "\n": false, "^virtual\n": false,
	} {
		if got := eclean.ParseExclusions(text).Keeps(jdk); got != want {
			t.Errorf("%q: Keeps(%s) = %t; want %t", text, jdk, got, want)
		}
	}

	local := eclean.ParseExclusions("local/*\n")
	if !local.Keeps("local/tool") || !local.KeepsFile("local-1.tar.gz") {
		t.Error("local/* does not keep local/tool, or the distfiles that it matches as eclean reads it")
	}
}

func TestExclusionsKeepTheDistfileThatALineNames(t *testing.T) {
	t.Parallel()

	// As a regular expression, gtk+ is one k or more: eclean compares the line with the name first.
	got := unneededDistfiles(t, system(t), "gtk+-2.24.tar.xz\n", "gtk+-2.24.tar.xz", "gtk+-2.22.tar.xz")
	if want := []string{"gtk+-2.22.tar.xz"}; !slices.Equal(got, want) {
		t.Errorf("Distfiles() = %q; want %q", got, want)
	}
}

func TestExclusionsKeepTheDistfilesOfAnEbuildWithoutMetadata(t *testing.T) {
	t.Parallel()

	const local = "/var/db/repos/local"

	// A local overlay has no metadata cache: the Manifest tells what its ebuilds fetch.
	tree := system(t)
	tree.Repo("local", local, portagetest.Main)
	tree.Ebuild("local", "app-misc/kept-3", nil)
	tree.File(local+"/app-misc/kept/Manifest",
		"DIST upstream.zip 1 BLAKE2B 00 SHA512 00\nMISC metadata.xml 1 BLAKE2B 00 SHA512 00\n")

	got := unneededDistfiles(t, tree, "app-misc/kept\n", "upstream.zip", "metadata.xml", "other.zip")
	if want := []string{"metadata.xml", "other.zip"}; !slices.Equal(got, want) {
		t.Errorf("Distfiles() = %q; want %q", got, want)
	}
}

func TestReadExclusionsRefusesAPatternThatItCannotMatch(t *testing.T) {
	t.Parallel()

	tree := system(t)

	// With the first, eclean keeps every distfile of linux but those of 6.1; the others are no regular expression for
	// it either, and stand for themselves.
	const python = `^linux-(?!6\.1)`

	tree.File("/etc/eclean/distfiles.exclude", python+"\nfoo[1.zip\n*bar\n")
	tree.File("/etc/eclean/packages.exclude", python+"\n")

	_, err := eclean.ReadExclusions(tree.Root(), "", "distfiles")
	if err == nil || !strings.HasSuffix(err.Error(), ": "+python) {
		t.Errorf("ReadExclusions() of the distfiles = %v; want an error that names %s alone", err, python)
	}

	// No regular expression keeps a binary package.
	_, err = eclean.ReadExclusions(tree.Root(), "", "packages")
	if err != nil {
		t.Errorf("ReadExclusions() of the packages = %v", err)
	}
}

func TestDistfilesNeedWhatTellsTheFilesInUse(t *testing.T) {
	t.Parallel()

	// A directory in the place of a file, and a file in that of a directory, fail to read also for root.
	const environment = "/var/db/pkg/app-misc/%s/environment.bz2"

	for name, test := range map[string]struct{ file, content, exclusions, want string }{
		"damaged environment": {fmt.Sprintf(environment, goneVersion), "damaged", "", "app-misc/gone-1"},
		"environment of a live package": {
			fmt.Sprintf(environment, "live-1"), "damaged", "", "app-misc/live-1",
		},
		"category that the exclusions keep": {portagetest.MainLocation + "/sys-apps", "", "sys-apps\n", "sys-apps"},
		"checkouts":                         {distdir + "/git3-src", "", "", "git3-src"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := system(t)
			tree.Installed(appMisc+"/"+goneVersion, "0", nil)
			tree.Ebuild(portagetest.Main, "app-misc/live-1", nil)
			tree.Installed("app-misc/live-1", "0", map[string]string{properties: "live"})
			tree.File(path.Join(distdir, "other-1.tar.gz"), "1")
			vdbtest.Dir(t, tree.Dir, distdir)
			tree.File(test.file, test.content)

			files, err := open(t, tree).Distfiles(t.Context(), eclean.ParseExclusions(test.exclusions))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Distfiles() = %q, %v; want an error that names %s", describe(files), err, test.want)
			}
		})
	}
}

func TestPackagesKeepWhatTheyCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}

	tree := system(t)
	name := "app-misc/gone-1.tbz2"
	binpkg(t, tree, name, ecleantest.Xpak(map[string]string{category: appMisc, "PF": goneVersion}), 1000)

	chmod(t, filepath.Join(tree.Dir, pkgdir, name), 0)

	files, warnings, err := open(t, tree).Packages(t.Context(), eclean.ParseExclusions(""))
	if err != nil || len(files) != 0 || len(warnings) != 1 ||
		!strings.HasPrefix(warnings[0], path.Join(pkgdir, name)+" kept: ") ||
		!strings.HasSuffix(warnings[0], "permission denied") {
		t.Errorf("Packages() = %q, %q, %v; want none, and a warning that tells why", describe(files), warnings, err)
	}
}

func TestPackagesKeepTheBuildsOfAnInstallationOfUnknownTime(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.Installed("app-misc/untold-1", "0", nil)
	binpkg(t, tree, "app-misc/untold-1.tbz2",
		ecleantest.Xpak(map[string]string{category: appMisc, "PF": "untold-1", buildTime: "50"}), 1000)

	files, _, err := open(t, tree).Packages(t.Context(), eclean.ParseExclusions(""))
	if err != nil || len(files) != 0 {
		t.Errorf("Packages() = %q, %v; want none", describe(files), err)
	}
}

// interrupted is a context that ends once it was asked for its end left times.
type interrupted struct{ left int }

func (*interrupted) Deadline() (time.Time, bool) { return time.Time{}, false }

func (*interrupted) Done() <-chan struct{} { return nil }

func (*interrupted) Value(any) any { return nil }

func (c *interrupted) Err() error {
	if c.left == 0 {
		return context.Canceled
	}

	c.left--

	return nil
}

func TestPackagesStop(t *testing.T) {
	t.Parallel()

	tree := system(t)
	sys := open(t, tree)
	binpkg(t, tree, "app-misc/gone-1.tbz2",
		ecleantest.Xpak(map[string]string{category: appMisc, "PF": goneVersion}), 1000)

	// It finds the package, and is told to stop before it reads it.
	files, _, err := sys.Packages(&interrupted{left: 1}, eclean.ParseExclusions(""))
	if !errors.Is(err, context.Canceled) || len(files) != 0 {
		t.Errorf("Packages() = %q, %v; want %v", describe(files), err, context.Canceled)
	}
}

// Trigger: an exclusion line with a repetition that Python reads and Go does not: "{,3}", which Go takes as text, and
// the possessive "++" of Python 3.11, which made the line a plain name. eclean keeps those distfiles; glus removed them
// without a word.
func TestTheRepetitionsOfPythonKeepTheirDistfiles(t *testing.T) {
	t.Parallel()

	const plan = "plan-12.zip"

	for line, names := range map[string][]string{
		`plan-[0-9]{,3}\.zip`:          {plan, "plan-.zip"},
		`plan-[0-9]{,3}+\.zip`:         {plan},
		`plan-\d++\.zip`:               {plan},
		`plan-(?:1|2)*+\.zip`:          {plan},
		`plan\{,3}\.zip`:               {"plan{,3}.zip"},
		`plan\++-\d++\.zip`:            {"plan++-1.zip"},
		`libsigc++-2.10.tar.xz`:        {"libsigc++-2.10.tar.xz"},
		`libsigc++-2.10.tar.xz.backup`: {"libsigc++-2.10.tar.xz.backup"},
	} {
		got := unneededDistfiles(t, system(t), line+"\n", append(names, "other-1.zip")...)
		if want := []string{"other-1.zip"}; !slices.Equal(got, want) {
			t.Errorf("%s: Distfiles() = %q; want %q", line, got, want)
		}
	}
}

// Trigger: a line with a possessive repetition and, after it, something that Go cannot match: the first error alone
// told whether the line was one of Python.
func TestAPossessiveRepetitionHidesNoUnsupportedPattern(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(eclean.ConfDir+"/distfiles.exclude", `plan-\d++(?!x)\.zip`+"\n")

	_, err := eclean.ReadExclusions(tree.Root(), "", "distfiles")
	if err == nil {
		t.Error("ReadExclusions() took a line that Go cannot match")
	}
}

// Trigger: the ebuild of the installed version changed since its metadata were cached, as one that a local overlay
// edits in place, or an overlay without a cache has it over the version of another repository. What Portage fetched for
// the installed one is in its environment; glus removed it, as it believed the old entry, or the other repository.
func TestDistfilesKeepThoseOfAnInstalledVersionWithoutCurrentMetadata(t *testing.T) {
	t.Parallel()

	const cpv = "app-misc/gone-9999"

	old := map[string]string{srcURI: "https://example.org/old.tar.gz", "_md5_": portagetest.StaleDigest}
	stale := system(t)
	stale.Ebuild(portagetest.Main, cpv, old)

	uncached := system(t)
	uncached.Repo("local", "/var/db/repos/local", portagetest.Main)
	uncached.Ebuild(portagetest.Main, cpv, map[string]string{srcURI: "https://example.org/old.tar.gz"})
	uncached.Ebuild("local", cpv, nil)

	for name, tree := range map[string]*portagetest.Tree{"stale": stale, "uncached": uncached} {
		got := unneededDistfiles(t, tree, "", "gone-1.tar.gz", "gone-manual-1.pdf", "old.tar.gz", "other-1.zip")
		if want := []string{"other-1.zip"}; !slices.Equal(got, want) {
			t.Errorf("%s: Distfiles() = %q; want %q", name, got, want)
		}
	}
}
