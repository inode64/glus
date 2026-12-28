package vdb_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	bashPath = "/usr/bin/bash"
	bashCPV  = "app-shells/bash-5.2_p37"
	fooDir   = "/var/lib/foo"
	// pamCPV records a line that cannot be read.
	pamCPV = "sys-libs/pam-1.6.1"
	// linkedPackage is the package whose directory is a link in linkedDatabase.
	linkedPackage = "app-misc/one-1"
)

// mergedUsr is a merged-usr tree with a relative and an absolute directory link and a few packages.
func mergedUsr(t *testing.T) (*fsroot.Root, *vdb.DB) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.Dir(t, dir, "/usr/bin")
	vdbtest.Dir(t, dir, "/usr/lib64/security")
	vdbtest.Link(t, dir, "/bin", "usr/bin")
	vdbtest.Link(t, dir, "/lib64", "/usr/lib64")

	vdbtest.Install(t, dir, "sys-apps/baselayout-2.17", "0", "sym /bin -> usr/bin 1", "dir /var", "dir /var/lib")
	vdbtest.Install(t, dir, bashCPV, "0", "dir /bin", "obj /bin/bash 0 1", "sym /bin/sh -> bash 1")
	vdbtest.Install(t, dir, pamCPV, "0", "obj /lib64/security/pam_unix.so 0 1", "broken line")
	vdbtest.Install(t, dir, "app-misc/foo-1-r1", "2/2.1",
		"dir /var/lib/foo", "obj /var/lib/foo/.keep_app-misc_foo-2 0 1", "obj /var/lib/.keep_app-misc_other-0 0 1")
	vdbtest.Install(t, dir, "dev-database/mariadb-11.4.5", "0", "dir /var/lib/mysql", "dir /var/lib/foo")

	vdbtest.Dir(t, dir, "/var/db/pkg/app-misc/-MERGING-bar-2")
	vdbtest.Dir(t, dir, "/var/db/pkg/app-misc/baz-1")
	vdbtest.Dir(t, dir, "/var/db/pkg/app-misc/not a package")
	vdbtest.File(t, dir, "/var/db/pkg/app-misc/stray-file", "")

	root, database := openTree(t, dir)

	return root, database
}

// openTree opens the tree at dir and its package database.
func openTree(tb testing.TB, dir string) (*fsroot.Root, *vdb.DB) {
	tb.Helper()

	root := vdbtest.Root(tb, dir)

	database, err := vdb.Open(root)
	if err != nil {
		tb.Fatal(err)
	}

	return root, database
}

func build(t *testing.T, database *vdb.DB) *pkgdb.Index {
	t.Helper()

	index, err := pkgdb.BuildIndex(
		t.Context(),
		database.Source(),
		pkgdb.IndexOptions{StatePrefixes: []string{"/var/lib/"}},
	)
	if err != nil {
		t.Fatal(err)
	}

	return index
}

func TestIndexFindsPathsThroughMergedDirectories(t *testing.T) {
	t.Parallel()

	_, database := mergedUsr(t)
	index := build(t, database)

	tests := map[string]pkgdb.Flags{
		bashPath:                          pkgdb.FlagObj | pkgdb.FlagTarget,
		"/bin/bash":                       pkgdb.FlagObj,
		"/usr/bin/sh":                     pkgdb.FlagSym,
		"/usr/lib64/security/pam_unix.so": pkgdb.FlagObj,
		"/lib64/security/pam_unix.so":     pkgdb.FlagObj,
		"/usr/lib64/security":             pkgdb.FlagParent,
		"/usr/bin":                        pkgdb.FlagDir | pkgdb.FlagTarget | pkgdb.FlagParent,
		"/":                               pkgdb.FlagParent,
	}
	for name, want := range tests {
		owner, found := index.Lookup(name)
		if !found || owner.Flags&want != want {
			t.Fatalf("Lookup(%q) = %+v, %v; want flags %b", name, owner, found, want)
		}
	}

	owner, found := index.Lookup(bashPath)
	if !found || index.Packages()[owner.Package].ID != bashCPV {
		t.Fatalf("Lookup(bash) owner = %+v", owner)
	}

	owner, found = index.Lookup("/var/lib/foo")
	if !found || owner.Package != pkgdb.SeveralPackages {
		t.Fatalf("Lookup(/var/lib/foo) = %+v, %v; want several packages", owner, found)
	}

	for _, missing := range []string{"/usr/bin/zsh", "/bin/zsh", "/etc"} {
		if owner, found := index.Lookup(missing); found {
			t.Fatalf("Lookup(%q) = %+v; want not recorded", missing, owner)
		}
	}
}

func TestIndexDescribesTheDatabase(t *testing.T) {
	t.Parallel()

	_, database := mergedUsr(t)
	index := build(t, database)

	if !index.Installed("app-shells/bash") || index.Installed("app-misc/bar") || index.Installed("app-misc/baz") {
		t.Fatal("Installed() does not follow the packages with CONTENTS")
	}

	stats := index.Stats()
	malformed := []string{pamCPV}

	if stats.Packages != 5 || stats.Malformed != 1 || !slices.Equal(stats.MalformedPackages, malformed) {
		t.Fatalf("Stats() = %+v", stats)
	}

	foo := index.Packages()[0]
	if foo.Name != "app-misc/foo" || foo.Slot != "2/2.1" || foo.Repo != "gentoo" || foo.Version != "1-r1" ||
		foo.Upstream != "1" {
		t.Fatalf("Packages()[0] = %+v; want foo", foo)
	}
}

func TestIndexCollectsDirectoryFacts(t *testing.T) {
	t.Parallel()

	_, database := mergedUsr(t)
	index := build(t, database)

	keep := index.KeepDirs()
	if len(keep) != 1 || keep[0].Path != fooDir || !slices.Equal(keep[0].Packages, []int{0}) {
		t.Fatalf("KeepDirs() = %+v; want only the directory of foo's own keep file", keep)
	}

	state := index.StateDirs()
	if len(state) != 2 || state[0].Path != fooDir || len(state[0].Packages) != 2 || state[1].Path != "/var/lib/mysql" {
		t.Fatalf("StateDirs() = %+v", state)
	}
}

func TestBusyListsMergesInProgress(t *testing.T) {
	t.Parallel()

	_, database := mergedUsr(t)

	busy, err := database.Busy(t.Context())
	want := []string{"app-misc/-MERGING-bar-2", "app-misc/baz-1", "app-misc/not a package"}

	if err != nil || !slices.Equal(busy, want) {
		t.Fatalf("Busy() = %q, %v; want %q", busy, err, want)
	}
}

func TestFingerprintChangesWithInstalledPackages(t *testing.T) {
	t.Parallel()

	root, database := mergedUsr(t)

	before, err := database.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}

	again, err := database.Fingerprint()
	if err != nil || again != before {
		t.Fatalf("Fingerprint() changed without a change: %q, %q, %v", before, again, err)
	}

	vdbtest.Install(t, root.Dir(), "app-misc/new-1", "0", "dir /opt")

	after, err := database.Fingerprint()
	if err != nil || after == before {
		t.Fatalf("Fingerprint() did not change after an install: %q, %v", after, err)
	}
}

func TestCanonicalResolvesTheDirectoryOnly(t *testing.T) {
	t.Parallel()

	root, _ := mergedUsr(t)

	for name, want := range map[string]string{
		"/":    "/",
		"/usr": "/usr",
		// The final name stays as written, even that of a link.
		"/bin":                        "/bin",
		"/bin/bash":                   bashPath,
		"bin//bash":                   bashPath,
		"/lib64/../bin/./bash":        bashPath,
		"/lib64/security/pam_unix.so": "/usr/lib64/security/pam_unix.so",
		"/usr/share/absent":           "/usr/share/absent",
	} {
		if got := pkgdb.Canonical(root, name); got != want {
			t.Errorf("Canonical(%q) = %q; want %q", name, got, want)
		}
	}
}

func TestFindOwnersReadsTheEntries(t *testing.T) {
	t.Parallel()

	root, database := mergedUsr(t)

	tests := map[string][]string{
		// bash records the file and a link to it; the file is the claim reported.
		pkgdb.Canonical(root, "/bin/bash"): {bashCPV + " obj /bin/bash"},
		// baselayout links /bin to it and bash records "dir /bin", which merges through that link.
		"/usr/bin":            {bashCPV + " dir /bin", "sys-apps/baselayout-2.17 target /bin"},
		"/usr/lib64/security": {"sys-libs/pam-1.6.1 parent /lib64/security/pam_unix.so"},
		"/usr/bin/zsh":        nil,
	}
	for target, want := range tests {
		owners, err := pkgdb.FindOwners(t.Context(), database.Source(), target)
		if err != nil {
			t.Fatal(err)
		}

		if got := describeOwners(owners); !slices.Equal(got, want) {
			t.Fatalf("FindOwners(%q) = %q; want %q", target, got, want)
		}
	}

	// At once, a package that names one target keeps being read for the others.
	targets := slices.Sorted(maps.Keys(tests))

	// pam records a line that cannot be read.
	owners, unread, err := pkgdb.FindOwnersOf(t.Context(), database.Source(), targets)
	if err != nil || len(owners) != len(targets) || len(unread) != 1 || unread[0].Package.ID != pamCPV ||
		unread[0].Lines != 1 {
		t.Fatalf("FindOwnersOf(%q) = %d results, %v unread, %v", targets, len(owners), unread, err)
	}

	for index, target := range targets {
		if got := describeOwners(owners[index]); !slices.Equal(got, tests[target]) {
			t.Fatalf("FindOwnersOf() for %q = %q; want %q", target, got, tests[target])
		}
	}

	if pkgdb.Canonical(root, "/") != "/" || pkgdb.LinkTarget(root, "/usr/bin/sh", "/bin/bash") != bashPath {
		t.Fatal("Canonical() or LinkTarget() does not resolve within the tree")
	}
}

func TestCanceledContextStopsReading(t *testing.T) {
	t.Parallel()

	_, database := mergedUsr(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := pkgdb.BuildIndex(ctx, database.Source(), pkgdb.IndexOptions{StatePrefixes: nil})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildIndex() error = %v; want context.Canceled", err)
	}

	_, err = pkgdb.FindOwners(ctx, database.Source(), bashPath)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FindOwners() error = %v; want context.Canceled", err)
	}
}

func TestOpenRequiresADatabase(t *testing.T) {
	t.Parallel()

	root := vdbtest.Root(t, t.TempDir())

	_, err := vdb.Open(root)
	if !errors.Is(err, vdb.ErrNoDatabase) {
		t.Fatalf("Open() error = %v; want ErrNoDatabase", err)
	}
}

func TestUnreadableContentsIsAnError(t *testing.T) {
	t.Parallel()

	root, database := mergedUsr(t)
	// A directory where CONTENTS should be is unreadable as a file.
	vdbtest.Dir(t, root.Dir(), "/var/db/pkg/app-misc/broken-1/CONTENTS")

	_, err := pkgdb.BuildIndex(t.Context(), database.Source(), pkgdb.IndexOptions{StatePrefixes: nil})
	if err == nil {
		t.Fatal("BuildIndex() ignored an unreadable CONTENTS")
	}
}

func describeOwners(owners []pkgdb.Ownership) []string {
	described := make([]string, 0, len(owners))
	for _, owner := range owners {
		described = append(described, owner.Package.ID+" "+claimName(owner.Flags)+" "+owner.Entry.Path)
	}

	return described
}

func claimName(flags pkgdb.Flags) string {
	switch {
	case flags&pkgdb.FlagParent != 0:
		return "parent"
	case flags&pkgdb.FlagTarget != 0:
		return "target"
	case flags&pkgdb.FlagDir != 0:
		return "dir"
	default:
		return "obj"
	}
}

// BenchmarkBuildIndex indexes 400 packages of 300 entries each, below directories reached through links as on a
// merged-usr system, as glus lostfiles does before it scans.
func BenchmarkBuildIndex(b *testing.B) {
	dir := b.TempDir()
	vdbtest.Dir(b, dir, "/usr/bin")
	vdbtest.Dir(b, dir, "/usr/lib64")
	vdbtest.Link(b, dir, "/bin", "usr/bin")
	vdbtest.Link(b, dir, "/lib64", "usr/lib64")

	for pkg := range 400 {
		share := fmt.Sprintf("/usr/share/package%03d", pkg)
		contents := make([]string, 0, 305)
		contents = append(
			contents,
			"dir /usr",
			"dir /usr/share",
			"dir "+share,
			fmt.Sprintf("obj /bin/tool%03d 0 1", pkg),
			fmt.Sprintf("sym /lib64/libpackage%03d.so -> libpackage%03d.so.1 1", pkg, pkg),
		)

		for sub := range 10 {
			contents = append(contents, fmt.Sprintf("dir %s/sub%d", share, sub))
			for file := range 29 {
				contents = append(contents, fmt.Sprintf("obj %s/sub%d/file%02d 0 1", share, sub, file))
			}
		}

		vdbtest.Install(b, dir, fmt.Sprintf("app-misc/package%03d-1", pkg), "0", contents...)
	}

	_, database := openTree(b, dir)

	for b.Loop() {
		_, err := pkgdb.BuildIndex(
			b.Context(),
			database.Source(),
			pkgdb.IndexOptions{StatePrefixes: []string{"/var/lib/"}},
		)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestEnvironmentReadsTheValuesAsPortageDoes(t *testing.T) {
	t.Parallel()

	root, database := mergedUsr(t)
	vdbtest.Install(t, root.Dir(), "app-misc/live-9999", "0", "dir /opt")
	vdbtest.Environment(t, root.Dir(), "app-misc/live-9999")

	pkg := vdb.Package{
		CPV: atom.CPV{Category: "app-misc", Name: "live", Version: "9999", Revision: ""},
		Slot: atom.Slot{
			Main: "0", Sub: "",
		},
		Repo: "",
	}

	got, err := database.Environment(pkg, "SRC_URI", "DESCRIPTION", "EVCS_STORE_DIRS", "PATH", "UNSET")
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"SRC_URI": "https://example.org/gone-1.tar.gz\n" +
			"\tdoc? ( https://example.org/manual.pdf -> gone-manual-1.pdf )",
		"DESCRIPTION":     `A \"quoted\"` + "\nword",
		"EVCS_STORE_DIRS": `([0]="/var/cache/distfiles/git3-src/example_live.git")`,
		"PATH":            "/usr/bin:/bin",
	}
	if !maps.Equal(got, want) {
		t.Errorf("Environment() = %q; want %q", got, want)
	}

	pkg.CPV.Name = "absent"

	_, err = database.Environment(pkg, "SRC_URI")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Environment() of a package without one = %v; want %v", err, fs.ErrNotExist)
	}
}

func TestEnvironmentReadsTheValuesThatBashEscapes(t *testing.T) {
	t.Parallel()

	root, database := mergedUsr(t)
	vdbtest.Install(t, root.Dir(), "app-misc/quoted-1", "0", "dir /opt")
	vdbtest.QuotedEnvironment(t, root.Dir(), "app-misc/quoted-1")

	pkg := vdb.Package{
		CPV:  atom.CPV{Category: "app-misc", Name: "quoted", Version: "1", Revision: ""},
		Slot: atom.Slot{Main: "0", Sub: ""}, Repo: "",
	}

	got, err := database.Environment(pkg, "SRC_URI", "DESCRIPTION")
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"SRC_URI":     "\n\thttps://example.org/plain-1.tar.gz\n\thttps://example.org/v1.tar.gz -> it's-1.tar.gz",
		"DESCRIPTION": "back\\slash \x1b[1mñ\x01\xff",
	}
	if !maps.Equal(got, want) {
		t.Errorf("Environment() = %q; want %q", got, want)
	}
}

func TestDependenciesFollowTheUseFlagsOfTheBuild(t *testing.T) {
	t.Parallel()

	root, database := mergedUsr(t)
	meta := "/var/db/pkg/" + bashCPV + "/"
	vdbtest.File(t, root.Dir(), meta+"USE", "readline\n")
	vdbtest.File(t, root.Dir(), meta+"RDEPEND", "readline? ( sys-libs/readline ) nls? ( sys-devel/gettext )\n")
	vdbtest.File(t, root.Dir(), meta+"BDEPEND", "|| ( sys-devel/bison\n")
	vdbtest.File(t, root.Dir(), meta+"IDEPEND", "app-misc/after\n")

	pkg := vdb.Package{
		CPV:  atom.CPV{Category: "app-shells", Name: "bash", Version: "5.2_p37", Revision: ""},
		Slot: atom.Slot{Main: "0", Sub: ""},
		Repo: "",
	}

	var (
		problems []string
		seen     []string
	)

	for key, tree := range database.Dependencies(pkg, func(key string, _ error) { problems = append(problems, key) }) {
		seen = append(seen, key+": "+strings.Join(tree.Leaves(), " "))
		if key == "RDEPEND" {
			break
		}
	}

	// A file that is missing records nothing; the one that does not parse is a problem; the loop stops on break.
	want := []string{"DEPEND: ", "RDEPEND: sys-libs/readline"}
	if !slices.Equal(seen, want) || len(problems) != 0 {
		t.Errorf("Dependencies() = %q, problems %q; want %q", seen, problems, want)
	}

	seen = nil

	for key := range database.Dependencies(pkg, func(key string, _ error) { problems = append(problems, key) }) {
		seen = append(seen, key)
	}

	if !slices.Equal(seen, []string{"DEPEND", "RDEPEND", "PDEPEND", "IDEPEND"}) ||
		!slices.Equal(problems, []string{"BDEPEND"}) {
		t.Errorf("Dependencies() = %q, problems %q", seen, problems)
	}
}

func TestByCPGroupsTheVersionsOfAPackage(t *testing.T) {
	t.Parallel()

	pkgs := make([]vdb.Package, 0, 3)

	for _, cpv := range []string{"app-misc/foo-1", "app-misc/bar-2", "app-misc/foo-2"} {
		parsed, err := atom.ParseCPV(cpv)
		if err != nil {
			t.Fatal(err)
		}

		pkgs = append(pkgs, vdb.Package{CPV: parsed, Slot: atom.Slot{Main: "0", Sub: ""}, Repo: ""})
	}

	grouped := vdb.ByCP(pkgs)
	if len(grouped) != 2 || len(grouped["app-misc/foo"]) != 2 || grouped["app-misc/foo"][1].CPV.Version != "2" {
		t.Errorf("ByCP() = %v", grouped)
	}
}

func TestNumberAndFlagsReadWhatAPackageRecords(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.Install(t, dir, bashCPV, "0")
	vdbtest.File(t, dir, "/var/db/pkg/"+bashCPV+"/SIZE", "8123456\n")
	vdbtest.File(t, dir, "/var/db/pkg/"+bashCPV+"/BUILD_TIME", "soon\n")
	vdbtest.File(t, dir, "/var/db/pkg/"+bashCPV+"/IUSE", "+readline -static nls readline\n")
	vdbtest.File(t, dir, "/var/db/pkg/"+bashCPV+"/USE", "amd64 elibc_glibc readline\n")

	_, database := openTree(t, dir)

	packages, err := database.Packages(t.Context())
	if err != nil || len(packages) != 1 {
		t.Fatalf("packages %v, %v", packages, err)
	}

	for name, want := range map[string]int64{"SIZE": 8123456, "BUILD_TIME": -1, "COUNTER": -1} {
		number, recorded := database.Number(packages[0], name)
		if recorded != (want >= 0) || recorded && number != want || !recorded && number != 0 {
			t.Errorf("%s: %d, %t; want %d", name, number, recorded, want)
		}
	}

	want := []vdb.Flag{
		{Name: "nls", Enabled: false},
		{Name: "readline", Enabled: true},
		{Name: "static", Enabled: false},
	}
	if flags := database.Flags(packages[0]); !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
}

// Trigger: the system went down before the content of CONTENTS reached the disk, which leaves an empty file, while
// SIZE tells that the package installed files. The CONTENTS of a virtual package is empty too, with a SIZE of 0.
func TestAnEmptyRecordOfAPackageWithFilesIsDamaged(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	for name, size := range map[string]string{"app-misc/lost-1": "5120\n", "virtual/none-1": "0\n", "virtual/old-1": ""} {
		vdbtest.Install(t, dir, name, "0")
		vdbtest.File(t, dir, "/var/db/pkg/"+name+"/CONTENTS", "")

		if size != "" {
			vdbtest.File(t, dir, "/var/db/pkg/"+name+"/SIZE", size)
		}
	}

	database, err := vdb.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	index, err := pkgdb.BuildIndex(t.Context(), database.Source(), pkgdb.IndexOptions{StatePrefixes: nil})
	if err != nil {
		t.Fatal(err)
	}

	damaged := index.Stats().MalformedPackages
	if !slices.Equal(damaged, []string{"app-misc/lost-1"}) {
		t.Errorf("damaged %q; want app-misc/lost-1 alone", damaged)
	}
}

// linkedDatabase is a database where a category and a package are links to directories elsewhere, with the
// directory of its tree.
func linkedDatabase(t *testing.T) (string, *vdb.DB) {
	t.Helper()

	dir := t.TempDir()

	vdbtest.Install(t, dir, "app-misc/real-1", "0", "obj /usr/bin/real 0 1")
	vdbtest.Install(t, dir, linkedPackage, "0", "obj /usr/bin/one 0 1")
	vdbtest.Install(t, dir, "sys-kernel/moved-1", "0", "obj /usr/bin/moved 0 1")
	vdbtest.File(t, dir, "/srv/file", "")

	for from, target := range map[string]string{"sys-kernel": "../../../srv/sys-kernel", linkedPackage: "/srv/one-1"} {
		err := os.Rename(filepath.Join(dir, vdb.DatabaseDir, from), filepath.Join(dir, "srv", filepath.Base(from)))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, dir, vdb.DatabaseDir+"/"+from, target)
	}

	vdbtest.Link(t, dir, vdb.DatabaseDir+"/app-misc/file-1", "/srv/file")

	database, err := vdb.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	return dir, database
}

// Trigger: a category, or a package, of /var/db/pkg is a link to a directory elsewhere, as after moving a part of a
// full /var: Portage and qlist follow it, and glus took its packages for not installed, so their files read as lost.
func TestLinkedDirectoriesOfTheDatabaseHoldPackages(t *testing.T) {
	t.Parallel()

	dir, database := linkedDatabase(t)

	packages, err := database.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(packages))
	for _, pkg := range packages {
		names = append(names, pkg.CPV.String())
	}

	if want := []string{linkedPackage, "app-misc/real-1", "sys-kernel/moved-1"}; !slices.Equal(names, want) {
		t.Errorf("packages %q; want %q", names, want)
	}

	// Installing a package changes the directory of the category, not the link to it.
	before, err := database.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}

	err = os.Chtimes(filepath.Join(dir, "srv", "sys-kernel"), time.Time{}, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}

	after, err := database.Fingerprint()
	if err != nil || after == before {
		t.Errorf("the fingerprint did not change with a linked category, %v", err)
	}
}

// Trigger: the link of a package in /var/db/pkg leads into a file system that is not mounted: its files read as lost.
func TestAPackageWhoseLinkLeadsNowhereIsUnknown(t *testing.T) {
	t.Parallel()

	dir, database := linkedDatabase(t)

	busy, err := database.Busy(t.Context())
	if err != nil || len(busy) > 0 {
		t.Errorf("Busy() = %q, %v; want none", busy, err)
	}

	err = os.RemoveAll(filepath.Join(dir, "srv", "one-1"))
	if err != nil {
		t.Fatal(err)
	}

	busy, err = database.Busy(t.Context())
	if err != nil || !slices.Equal(busy, []string{linkedPackage}) {
		t.Errorf("Busy() = %q, %v; want %s", busy, err, linkedPackage)
	}
}

// A binary package built with PKG_INSTALL_MASK=/boot on another host, which has no other file. SIZE is that of
// before the mask and CONTENTS is empty, so every scan of glus lostfiles was incomplete, and deleted nothing.
func TestTheRecordOfAMaskedBinaryPackageIsWhole(t *testing.T) {
	t.Parallel()

	const name = "sys-firmware/masked-1"

	dir := t.TempDir()
	vdbtest.Install(t, dir, name, "0")

	for file, content := range map[string]string{"CONTENTS": "", "SIZE": "5120\n", "PKG_INSTALL_MASK": "/boot\n"} {
		vdbtest.File(t, dir, vdb.DatabaseDir+"/"+name+"/"+file, content)
	}

	database, err := vdb.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	index, err := pkgdb.BuildIndex(t.Context(), database.Source(), pkgdb.IndexOptions{StatePrefixes: nil})
	if err != nil {
		t.Fatal(err)
	}

	if damaged := index.Stats().MalformedPackages; len(damaged) > 0 {
		t.Errorf("damaged %q; want none", damaged)
	}
}
