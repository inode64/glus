package revdep_test

import (
	"debug/elf"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/revdep"
	"github.com/inode64/glus/portage/revdep/revdeptest"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	gone    = "libgone.so.2"
	good    = "libgood.so.1"
	good32  = "libgood32.so.1"
	broken  = "/usr/bin/broken"
	wide    = elf.ELFCLASS64
	narrow  = elf.ELFCLASS32
	archive = "/usr/lib64/libbad.la"
)

// system is a tree with programs and libraries, some of them broken, and its settings.
func system(t *testing.T) *fsroot.Root {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/ld.so.conf", "# by env-update\ninclude ld.so.conf.d/*.conf\n/usr/lib64\n/usr/lib\n")
	vdbtest.File(t, dir, "/etc/ld.so.conf.d/05gcc.conf", "/usr/lib/gcc/x86_64-pc-linux-gnu/16\n")
	vdbtest.File(t, dir, "/etc/profile.env", "export PATH='/usr/local/bin:/opt/bin'\nexport MANPATH='/opt/man'\n")
	vdbtest.File(t, dir, "/etc/revdep-rebuild/60-revdep-rebuild",
		"SEARCH_DIRS=\"/bin /sbin /usr/bin /usr/sbin /lib* /usr/lib*\"\nSEARCH_DIRS_MASK=\"/lib*/modules\"\n")
	vdbtest.File(t, dir, "/etc/revdep-rebuild/61-vendor", "# a vendor's own libraries\n"+
		"SEARCH_DIRS=\"/opt/vendor -* /opt/skipped\"\nSEARCH_DIRS_MASK=\"/opt/vendor/bundled\"\n"+
		"LD_LIBRARY_MASK=\"libmasked.so.1\"\n")
	vdbtest.Link(t, dir, "/bin", "usr/bin")

	revdeptest.Object(t, dir, "/usr/lib64/"+good, wide, good)
	vdbtest.Link(t, dir, "/usr/lib64/libgood.so", good)
	revdeptest.Object(t, dir, "/usr/lib/"+good32, narrow, good32)
	revdeptest.Object(t, dir, "/usr/lib/prog32", narrow, "", good32)
	revdeptest.Object(t, dir, "/usr/bin/fine", wide, "", good, "libc.so.6", "libmasked.so.1")
	revdeptest.Object(t, dir, "/usr/lib64/libc.so.6", wide, "libc.so.6")
	revdeptest.Object(t, dir, broken, wide, "", good, gone)
	revdeptest.Object(t, dir, "/usr/bin/wrongclass", wide, "", good32)
	revdeptest.Object(t, dir, "/usr/bin/absolute", wide, "", "/usr/lib64/"+good, "/usr/lib64/nothere.so")
	revdeptest.Object(t, dir, "/usr/lib64/plugin/libplug.so", wide, "libplug.so", gone)
	revdeptest.Object(t, dir, "/opt/vendor/bin/run", wide, "", gone)
	revdeptest.Object(t, dir, "/opt/vendor/bundled/tool", wide, "", gone)
	revdeptest.Object(t, dir, "/opt/bin/tool", wide, "", gone)
	revdeptest.Object(t, dir, "/opt/skipped/tool", wide, "", gone)
	revdeptest.Object(t, dir, "/opt/elsewhere/tool", wide, "", gone)
	revdeptest.Object(t, dir, "/lib/modules/6.12.1/extra.so", wide, "extra.so", gone)
	vdbtest.Link(t, dir, "/usr/lib64/linked", "/opt/elsewhere")
	vdbtest.File(t, dir, "/usr/bin/script", "#!/bin/sh\n")
	vdbtest.File(t, dir, "/usr/lib64/libgood.la", "dependency_libs=' -L/usr/lib64 -lgood /usr/lib64/libgood.la'\n")
	vdbtest.File(t, dir, archive, "# libbad.la\ndependency_libs=' -lgone -lgood /usr/lib64/libnothere.la'\n")

	root := vdbtest.Root(t, dir)

	return root
}

func describe(found []revdep.Broken) string {
	lines := make([]string, 0, len(found))
	for _, file := range found {
		lines = append(lines, file.Path+": "+strings.Join(file.Missing, " "))
	}

	return strings.Join(lines, "\n")
}

func TestFindTellsWhatEachFileMisses(t *testing.T) {
	t.Parallel()

	root := system(t)

	found, err := revdep.Find(t.Context(), root, revdep.Options{SearchDirs: "", SearchDirsMask: "", LibraryMask: ""})
	if err != nil {
		t.Fatal(err)
	}

	want := strings.Join([]string{
		"/opt/bin/tool: " + gone,
		"/opt/vendor/bin/run: " + gone,
		"/usr/bin/absolute: /usr/lib64/nothere.so",
		broken + ": " + gone,
		"/usr/bin/wrongclass: " + good32,
		archive + ": -lgone /usr/lib64/libnothere.la",
		"/usr/lib64/plugin/libplug.so: " + gone,
	}, "\n")
	if got := describe(found); got != want {
		t.Errorf("Find() =\n%s\nwant:\n%s", got, want)
	}
}

func TestFindTakesTheSettingsOfTheEnvironmentToo(t *testing.T) {
	t.Parallel()

	root := system(t)
	revdeptest.Object(t, root.Dir(), "/srv/app/bin/run", wide, "", gone)

	found, err := revdep.Find(t.Context(), root, revdep.Options{
		SearchDirs: "/srv/app", SearchDirsMask: "/opt/vendor /opt/bin", LibraryMask: gone,
	})
	if err != nil {
		t.Fatal(err)
	}

	want := "/usr/bin/absolute: /usr/lib64/nothere.so\n/usr/bin/wrongclass: " + good32 + "\n" + archive +
		": -lgone /usr/lib64/libnothere.la"
	if got := describe(found); got != want {
		t.Errorf("Find() =\n%s\nwant:\n%s", got, want)
	}
}

func TestFindReadsTheDirectoriesOfLinesThatEndInAComment(t *testing.T) {
	t.Parallel()

	root := system(t)
	vdbtest.File(t, root.Dir(), "/etc/ld.so.conf.d/10vendor.conf", "/opt/acme/lib # vendor libraries\n")
	revdeptest.Object(t, root.Dir(), "/opt/acme/lib/libv.so.1", wide, "libv.so.1", "libc.so.6")
	revdeptest.Object(t, root.Dir(), "/usr/bin/vendored", wide, "", "libv.so.1", "libc.so.6")

	found, err := revdep.Find(t.Context(), root, revdep.Options{SearchDirs: "", SearchDirsMask: "", LibraryMask: ""})
	if err != nil {
		t.Fatal(err)
	}

	if got := describe(found); strings.Contains(got, "/usr/bin/vendored") {
		t.Errorf("Find() =\n%s", got)
	}
}

func TestOwnersFindTheFilesThroughTheLinksOfTheirDirectories(t *testing.T) {
	t.Parallel()

	root := system(t)
	vdbtest.Install(t, root.Dir(), "app-misc/broken-1", "0", "dir /bin", "obj /bin/broken 0 1")
	vdbtest.Install(t, root.Dir(), "app-misc/plug-2", "2", "sym /usr/lib64/plugin/libplug.so -> elsewhere 1",
		"obj /usr/lib64/plugin/other.so 0 1")
	vdbtest.Install(t, root.Dir(), "dev-libs/bad-3", "0", "obj "+archive+" 0 1")

	database, err := vdb.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	owners, err := revdep.Owners(t.Context(), root, database,
		[]string{broken, "/usr/lib64/plugin/libplug.so", archive, "/opt/bin/tool"})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, name := range slices.Sorted(maps.Keys(owners)) {
		for _, pkg := range owners[name] {
			got = append(got, fmt.Sprintf("%s %s:%s", name, pkg.CPV, pkg.Slot.Main))
		}
	}

	want := []string{broken + " app-misc/broken-1:0", archive + " dev-libs/bad-3:0"}
	if !slices.Equal(got, want) {
		t.Errorf("Owners() = %q, want %q", got, want)
	}
}
