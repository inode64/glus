package querycmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rootFlag   = "--root"
	jsonFlag   = "--json"
	typeFlag   = "--type"
	bash       = "bash"
	bashCPV    = "app-shells/bash-5.3"
	bashPath   = "/usr/bin/bash"
	libfooCPV  = "dev-libs/libfoo-1.2"
	libfooSlot = "0/1"
	libfooPath = "/usr/lib64/libfoo.so.1"
	pkgdir     = "/var/db/pkg/"
)

// system is a merged-usr tree with bash, which records its files through /bin, a library whose links point to
// it, and a package in two slots.
func system(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.Dir(t, dir, "/usr/bin")
	vdbtest.Dir(t, dir, "/usr/lib64")
	vdbtest.Link(t, dir, "/bin", "usr/bin")

	vdbtest.Install(t, dir, "sys-apps/baselayout-2.18", "0", "sym /bin -> usr/bin 1", "dir /usr", "dir /usr/bin")
	vdbtest.Install(t, dir, bashCPV, "0", "dir /bin", "sym /bin/sh -> bash 1", "obj /bin/bash 0123 1")
	vdbtest.Install(t, dir, libfooCPV, libfooSlot, "dir /usr/lib64/foo", "obj /usr/lib64/foo/plugin.so 0 1",
		"sym /usr/lib64/libfoo.so -> libfoo.so.1 1", "obj "+libfooPath+" abcd 2")
	vdbtest.File(t, dir, pkgdir+libfooCPV+"/IUSE", "+ssl static-libs -test python_targets_python3_14\n")
	vdbtest.File(t, dir, pkgdir+libfooCPV+"/USE", "abi_x86_64 amd64 python_targets_python3_14 ssl\n")
	vdbtest.Install(t, dir, "dev-lang/foo-1", "1", "obj /usr/bin/foo-1 0 1")
	vdbtest.Install(t, dir, "dev-lang/foo-2", "2", "obj /usr/bin/foo-2 0 1")

	return dir
}

func query(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), args, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestBelongs(t *testing.T) {
	t.Parallel()

	dir := system(t)

	status, stdout, stderr := query(t, "belongs", rootFlag, dir, "/bin/bash", libfooPath, "/usr/lib64/foo",
		"/usr/bin", "/usr/bin/zsh")

	want := bashCPV + ": /bin/bash\n" +
		// libfoo records the library, and a link to it, which does not count then.
		libfooCPV + ": " + libfooPath + "\n" +
		libfooCPV + ": /usr/lib64/foo\n" +
		// bash records "dir /bin", which merges through the link of baselayout; foo records no directory.
		bashCPV + ": /usr/bin (dir /bin)\n" +
		"dev-lang/foo-1: /usr/bin (directory above obj /usr/bin/foo-1)\n" +
		"dev-lang/foo-2: /usr/bin (directory above obj /usr/bin/foo-2)\n" +
		"sys-apps/baselayout-2.18: /usr/bin\n"
	if status != cli.ExitFound || stdout != want || stderr != "glus query: /usr/bin/zsh: recorded by no package\n" {
		t.Fatalf("query belongs = %d, stdout %q, stderr %q; want stdout %q", status, stdout, stderr, want)
	}

	status, stdout, stderr = query(t, "belongs", rootFlag, dir, bashPath, "/usr/lib64")
	want = bashCPV + ": " + bashPath + " (obj /bin/bash)\n" +
		libfooCPV + ": /usr/lib64 (directory above dir /usr/lib64/foo)\n"

	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("query belongs = %d, stdout %q, stderr %q; want stdout %q", status, stdout, stderr, want)
	}
}

func TestBelongsTellsTheTargetOfALink(t *testing.T) {
	t.Parallel()

	dir := system(t)
	// Another package links to the library of libfoo, which records it itself.
	vdbtest.Install(t, dir, "app-misc/other-1", "0", "sym /usr/lib64/libfoo-compat.so -> libfoo.so.1 1")

	status, stdout, _ := query(t, "belongs", rootFlag, dir, libfooPath)

	want := "app-misc/other-1: " + libfooPath + " (target of sym /usr/lib64/libfoo-compat.so -> libfoo.so.1)\n" +
		libfooCPV + ": " + libfooPath + "\n"
	if status != cli.ExitOK || stdout != want {
		t.Fatalf("query belongs = %d, stdout %q; want %q", status, stdout, want)
	}
}

func TestBelongsLeavesTheDirectoryOfALinkTarget(t *testing.T) {
	t.Parallel()

	// jdk links into /etc/ssl/java, which it does not record, nor anything below it.
	dir := system(t)
	vdbtest.Install(t, dir, "dev-java/jdk-1", "0", "dir /opt/jdk", "sym /opt/jdk/cacerts -> /etc/ssl/java/cacerts 1")

	status, stdout, stderr := query(t, "belongs", rootFlag, dir, "/etc/ssl/java/cacerts", "/etc/ssl/java")
	if status != cli.ExitFound ||
		stdout != "dev-java/jdk-1: /etc/ssl/java/cacerts (target of sym /opt/jdk/cacerts -> /etc/ssl/java/cacerts)\n" ||
		stderr != "glus query: /etc/ssl/java: recorded by no package\n" {
		t.Fatalf("query belongs = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestBelongsAsJSON(t *testing.T) {
	t.Parallel()

	dir := system(t)

	status, stdout, _ := query(t, "belongs", jsonFlag, rootFlag, dir, "/bin/sh", "/usr/bin/zsh")
	if status != cli.ExitFound {
		t.Fatalf("query belongs --json = %d; want %d", status, cli.ExitFound)
	}

	var report pathsReport

	err := json.Unmarshal([]byte(stdout), &report)
	if err != nil {
		t.Fatalf("query belongs --json wrote %q: %v", stdout, err)
	}

	if len(report.Paths) != 2 || report.Paths[1].Path != "/usr/bin/zsh" || report.Paths[1].Owners == nil ||
		len(report.Paths[1].Owners) != 0 {
		t.Fatalf("query belongs --json = %+v", report)
	}

	owners := report.Paths[0].Owners
	if len(owners) != 1 || owners[0].Package != bashCPV || owners[0].Slot != "0" ||
		owners[0].Repository != gentooRepo || owners[0].Claim != claimEntry ||
		owners[0].Entry != (entryReport{Type: "sym", Path: "/bin/sh", Target: bash, MD5: "", MTime: 1}) {
		t.Fatalf("query belongs --json owners of /bin/sh = %+v", owners)
	}

	if !strings.Contains(stdout, `"claim":"entry","entry":{"type":"sym","path":"/bin/sh","target":"bash"`) {
		t.Fatalf("query belongs --json = %s", stdout)
	}
}

func TestFiles(t *testing.T) {
	t.Parallel()

	dir := system(t)

	for _, test := range []struct {
		want string
		args []string
	}{
		// Sorted, with the targets of the links.
		{
			args: []string{libfooCPV[:len(libfooCPV)-len("-1.2")]},
			want: "/usr/lib64/foo\n/usr/lib64/foo/plugin.so\n/usr/lib64/libfoo.so -> libfoo.so.1\n" + libfooPath + "\n",
		},
		{args: []string{typeFlag, "obj,sym", "=" + libfooCPV}, want: "/usr/lib64/foo/plugin.so\n" +
			"/usr/lib64/libfoo.so -> libfoo.so.1\n" + libfooPath + "\n"},
		{args: []string{"--type=dir", "libfoo"}, want: "/usr/lib64/foo\n"},
		// Several packages: each line starts with its own.
		{args: []string{fooName}, want: "dev-lang/foo-1: /usr/bin/foo-1\ndev-lang/foo-2: /usr/bin/foo-2\n"},
		{args: []string{"dev-lang/foo:2", "<dev-lang/foo-2"}, want: "dev-lang/foo-1: /usr/bin/foo-1\n" +
			"dev-lang/foo-2: /usr/bin/foo-2\n"},
		// A version without a category, as in portage-utils.
		{args: []string{">=foo-2"}, want: "/usr/bin/foo-2\n"},
		{args: []string{"=foo-1*", "~foo-1"}, want: "/usr/bin/foo-1\n"},
	} {
		status, stdout, stderr := query(t, append([]string{filesQuestion, rootFlag, dir}, test.args...)...)
		if status != cli.ExitOK || stdout != test.want || stderr != "" {
			t.Errorf("query files %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr, test.want)
		}
	}
}

func TestFilesTellsWhatMatchesNothing(t *testing.T) {
	t.Parallel()

	dir := system(t)

	status, stdout, stderr := query(t, filesQuestion, rootFlag, dir, bash, "zsh", ">=dev-lang/foo-3")
	if status != cli.ExitFound || stdout != "/bin\n/bin/bash\n/bin/sh -> bash\n" ||
		stderr != "glus query: no installed package matches zsh\nglus query: no installed package matches "+
			">=dev-lang/foo-3\n" {
		t.Fatalf("query files = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestFilesOfAnUnreadableDatabaseIsIncomplete(t *testing.T) {
	t.Parallel()

	dir := system(t)
	vdbtest.File(t, dir, pkgdir+bashCPV+"/CONTENTS", "obj /bin/bash 0123 1\nbroken\n")

	status, stdout, stderr := query(t, filesQuestion, rootFlag, dir, bash)
	if status != cli.ExitIncomplete || stdout != "/bin/bash\n" ||
		stderr != "glus query: "+bashCPV+": 1 line of CONTENTS could not be read\n" {
		t.Fatalf("query files = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestBelongsOfAnUnreadableDatabaseIsIncomplete(t *testing.T) {
	t.Parallel()

	// The line that cannot be read may record the path.
	dir := system(t)
	vdbtest.File(t, dir, pkgdir+bashCPV+"/CONTENTS", "obj /bin/bash 0123 1\nobj /bin/sh\n")

	status, stdout, stderr := query(t, "belongs", rootFlag, dir, "/bin/sh")
	if status != cli.ExitIncomplete || stdout != "" || stderr != "glus query: /bin/sh: recorded by no package\n"+
		"glus query: "+bashCPV+": 1 line of CONTENTS could not be read\n" {
		t.Fatalf("query belongs = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestFilesAsJSON(t *testing.T) {
	t.Parallel()

	dir := system(t)

	status, stdout, _ := query(t, filesQuestion, rootFlag, dir, jsonFlag, typeFlag, objectType, "libfoo", "baselayout")

	var report filesReport

	err := json.Unmarshal([]byte(stdout), &report)
	if status != cli.ExitOK || err != nil {
		t.Fatalf("query files --json = %d, %q: %v", status, stdout, err)
	}

	// baselayout records no file: its list is empty, not missing.
	if len(report.Packages) != 2 || report.Packages[0].Package != libfooCPV ||
		report.Packages[0].Slot != libfooSlot || report.Packages[1].Files == nil || len(report.Packages[1].Files) != 0 {
		t.Fatalf("query files --json = %+v", report)
	}

	files := report.Packages[0].Files
	if len(files) != 2 ||
		files[1] != (entryReport{Type: objectType, Path: libfooPath, Target: "", MD5: "abcd", MTime: 2}) {
		t.Fatalf("query files --json files of %s = %+v", libfooCPV, files)
	}
}

func TestUses(t *testing.T) {
	t.Parallel()

	dir := system(t)

	// The flags of IUSE alone, sorted, without the sign of their default.
	want := "+python_targets_python3_14\n+ssl\n-static-libs\n-test\n"

	status, stdout, stderr := query(t, "uses", rootFlag, dir, "libfoo")
	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("query uses = %d, stdout %q, stderr %q; want %q", status, stdout, stderr, want)
	}

	status, stdout, _ = query(t, usesQuestion, rootFlag, dir, jsonFlag, "libfoo", bash)
	if status != cli.ExitOK || !strings.Contains(stdout, `{"package":"`+bashCPV+`","slot":"0","repository":"gentoo",`+
		`"flags":[]}`) || !strings.Contains(stdout, `{"name":"ssl","enabled":true},{"name":"static-libs","enabled":false}`) {
		t.Fatalf("query uses --json = %d, %s", status, stdout)
	}
}

func TestQueryUsage(t *testing.T) {
	t.Parallel()

	dir := system(t)

	for _, test := range []struct {
		message string
		args    []string
	}{
		{args: nil, message: "glus query: ask belongs, depends, files, list, size or uses\n"},
		{
			args:    []string{"needs", bash},
			message: "glus query: unknown question needs: ask belongs, depends, files, list, size or uses\n",
		},
		{args: []string{"belongs"}, message: "glus query: belongs needs a PATH\n"},
		{args: []string{"uses"}, message: "glus query: uses needs a PACKAGE\n"},
		{args: []string{"belongs", "bin/bash"}, message: "glus query: PATH is not absolute: bin/bash\n"},
		{args: []string{filesQuestion, typeFlag, "obj,link", bash}, message: "glus query: unknown kind of path: link\n"},
		{args: []string{listQuestion, typeFlag, objectType}, message: "glus query: --type is for files alone\n"},
		{args: []string{usesQuestion, typeFlag, objectType, bash}, message: "glus query: --type is for files alone\n"},
		{args: []string{filesQuestion, "dev-lang/"}, message: "glus query: package: "},
		{args: []string{filesQuestion, "--bogus", bash}, message: "glus query: flag provided but not defined: -bogus\n"},
	} {
		status, stdout, stderr := query(t, append([]string{rootFlag, dir}, test.args...)...)
		if status != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, test.message) ||
			!strings.Contains(stderr, "\nusage: glus query belongs ") {
			t.Errorf("query %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr, test.message)
		}
	}

	status, stdout, stderr := query(t, "--help")
	if status != cli.ExitOK || !strings.HasPrefix(stdout, "usage: glus query belongs ") || stderr != "" {
		t.Fatalf("query --help = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	status, _, stderr = query(t, usesQuestion, rootFlag, t.TempDir(), bash)
	if status != cli.ExitUsage || !strings.Contains(stderr, "no installed-package database") {
		t.Fatalf("query without a database = %d, stderr %q", status, stderr)
	}
}

// dependents adds to the tree at dir packages that depend on libfoo: through two atoms, one of them in a
// "|| ( )" group and one with the sub-slot it was built against, under a USE flag it was built with and one it
// was built without, through a version that is not installed and through a blocker.
func dependents(t *testing.T, dir string) {
	t.Helper()

	vdbtest.Install(t, dir, "app-misc/user-1", "0")
	vdbtest.File(t, dir, pkgdir+"app-misc/user-1/DEPEND", "dev-libs/libfoo\n")
	vdbtest.File(t, dir, pkgdir+"app-misc/user-1/RDEPEND",
		"!<dev-libs/libfoo-1 dev-libs/libfoo:0/0= || ( app-misc/other dev-libs/libfoo ) app-shells/bash\n")
	vdbtest.Install(t, dir, "app-misc/ssl-1", "0")
	vdbtest.File(t, dir, pkgdir+"app-misc/ssl-1/RDEPEND", "ssl? ( >=dev-libs/libfoo-1 ) !ssl? ( dev-lang/foo:1 )\n")
	vdbtest.File(t, dir, pkgdir+"app-misc/ssl-1/USE", "amd64 ssl\n")
	vdbtest.Install(t, dir, "app-misc/nossl-1", "0")
	vdbtest.File(t, dir, pkgdir+"app-misc/nossl-1/RDEPEND", "ssl? ( dev-libs/libfoo )\n")
	vdbtest.Install(t, dir, "app-misc/newer-1", "0")
	vdbtest.File(t, dir, pkgdir+"app-misc/newer-1/RDEPEND", ">=dev-libs/libfoo-2\n")
}

func TestDepends(t *testing.T) {
	t.Parallel()

	dir := system(t)
	dependents(t, dir)

	want := "app-misc/ssl-1: >=dev-libs/libfoo-1 (RDEPEND)\n" +
		"app-misc/user-1: dev-libs/libfoo (DEPEND, RDEPEND in || ( ))\n" +
		"app-misc/user-1: dev-libs/libfoo:0/0= (RDEPEND)\n"

	status, stdout, stderr := query(t, dependsQuestion, rootFlag, dir, "libfoo")
	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("query depends = %d, stdout %q, stderr %q; want %q", status, stdout, stderr, want)
	}

	// The atom tells which of the packages asked about it names; foo-1 alone has a dependent.
	status, stdout, stderr = query(t, dependsQuestion, rootFlag, dir, "libfoo", fooName, "dev-lang/foo:2", "zsh")
	if status != cli.ExitFound || stdout != want ||
		stderr != "glus query: no installed package matches zsh\nglus query: no installed package depends on foo\n"+
			"glus query: no installed package depends on dev-lang/foo:2\n" {
		t.Fatalf("query depends = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestDependsAsJSON(t *testing.T) {
	t.Parallel()

	dir := system(t)
	dependents(t, dir)

	status, stdout, _ := query(t, dependsQuestion, jsonFlag, rootFlag, dir, "dev-libs/libfoo", bash)

	var report dependsReport

	err := json.Unmarshal([]byte(stdout), &report)
	if status != cli.ExitOK || err != nil || len(report.Dependents) != 2 {
		t.Fatalf("query depends --json = %d, %q: %v", status, stdout, err)
	}

	user := report.Dependents[1]
	if user.Package != "app-misc/user-1" || len(user.Dependencies) != 4 {
		t.Fatalf("query depends --json dependent = %+v", user)
	}

	anyOf := user.Dependencies[2]
	if anyOf.Atom != "dev-libs/libfoo" || anyOf.Variable != "RDEPEND" || !anyOf.AnyOf ||
		len(anyOf.Matches) != 1 || anyOf.Matches[0] != libfooCPV {
		t.Fatalf("query depends --json dependency = %+v", anyOf)
	}

	if user.Dependencies[3].Atom != "app-shells/bash" || user.Dependencies[3].Matches[0] != bashCPV {
		t.Fatalf("query depends --json dependency on bash = %+v", user.Dependencies[3])
	}
}

func TestDependsOnAMalformedStringIsIncomplete(t *testing.T) {
	t.Parallel()

	dir := system(t)
	dependents(t, dir)
	vdbtest.File(t, dir, pkgdir+"app-misc/newer-1/RDEPEND", "|| ( dev-libs/libfoo\n")

	status, stdout, stderr := query(t, dependsQuestion, rootFlag, dir, "libfoo")
	if status != cli.ExitIncomplete || !strings.Contains(stdout, "app-misc/user-1: ") ||
		!strings.HasPrefix(stderr, "glus query: app-misc/newer-1: RDEPEND: ") {
		t.Fatalf("query depends = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestSizeTellsTheLargestPackagesFirst(t *testing.T) {
	t.Parallel()

	dir := system(t)
	// libfoo and foo-1 record their size; bash, without it, is measured on the disk, without its link.
	vdbtest.File(t, dir, pkgdir+libfooCPV+"/SIZE", "3000\n")
	vdbtest.File(t, dir, pkgdir+"dev-lang/foo-1/SIZE", "1500\n")
	vdbtest.File(t, dir, pkgdir+"sys-apps/baselayout-2.18/SIZE", "0\n")
	vdbtest.File(t, dir, pkgdir+"dev-lang/foo-2/SIZE", "1500\n")
	vdbtest.File(t, dir, bashPath, strings.Repeat("b", 2048))

	status, stdout, stderr := query(t, "size", rootFlag, dir)
	want := "   2.9K  " + libfooCPV + " (2 files)\n" +
		"   2.0K  " + bashCPV + " (1 file)\n" +
		"   1.5K  dev-lang/foo-1 (1 file)\n" +
		"   1.5K  dev-lang/foo-2 (1 file)\n" +
		"      0  sys-apps/baselayout-2.18 (0 files)\n" +
		"5 packages, 7.9K\n"

	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("query size = %d, stdout %q, stderr %q; want stdout %q", status, stdout, stderr, want)
	}

	status, stdout, stderr = query(t, "size", jsonFlag, rootFlag, dir, bash, "zsh")

	var report sizesReport

	err := json.Unmarshal([]byte(stdout), &report)
	if err != nil || status != cli.ExitFound || stderr != missingZsh ||
		len(report.Packages) != 1 || report.Packages[0].Package != bashCPV || report.Packages[0].Size != 2048 ||
		report.Packages[0].Files != 1 || report.Size != 2048 {
		t.Fatalf("query size --json = %d, %+v, %v, stderr %q", status, report, err, stderr)
	}
}

func TestQueryReportsUnreadableSizeFileUnreadableDBAndCancelJSON(t *testing.T) {
	t.Parallel()

	t.Run("unreadable file on disk in size", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		vdbtest.Install(t, dir, "app-misc/foo-1", "0", "obj /etc/loop/file 0 1")
		vdbtest.Link(t, dir, "/etc/loop", "/etc/loop")

		status, _, stderr := query(t, "size", rootFlag, dir, "app-misc/foo")
		if status != cli.ExitIncomplete || !strings.Contains(stderr, "/etc/loop/file") {
			t.Fatalf("query size unreadable = %d, stderr %q; want %d", status, stderr, cli.ExitIncomplete)
		}
	})

	t.Run("unreadable vdb exits incomplete", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		vdbtest.Link(t, dir, "/var/db/pkg", "/var/db/pkg")

		status, _, stderr := query(t, "list", rootFlag, dir)
		if status != cli.ExitIncomplete {
			t.Fatalf("query list unreadable vdb = %d, stderr %q; want %d", status, stderr, cli.ExitIncomplete)
		}
	})

	t.Run("canceled json omits truncated output", func(t *testing.T) {
		t.Parallel()

		dir := system(t)

		for _, sub := range []string{"files", "size", "uses"} {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			var stdout, stderr bytes.Buffer

			args := []string{sub, jsonFlag, rootFlag, dir, bash}
			status := Run(ctx, args, &stdout, &stderr)

			if status != cli.ExitIncomplete || stdout.Len() != 0 {
				t.Errorf("canceled %q = %d, stdout %q, stderr %q; want %d and empty stdout",
					sub, status, stdout.String(), stderr.String(), cli.ExitIncomplete)
			}
		}
	})
}
