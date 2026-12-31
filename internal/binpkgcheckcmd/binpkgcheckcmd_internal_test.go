package binpkgcheckcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/eclean/ecleantest"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	category = "app-misc"
	rootFlag = "--root"
	pkgdir   = "/var/cache/binpkgs"
	pkgPath  = "app-misc/foo-1.tbz2"
	// index describes foo-1, of 3 bytes at 1000, with the MD5 of "foo".
	index = "PACKAGES: 1\nVERSION: 0\n\nCPV: app-misc/foo-1\nMD5: acbd18db4cc2f85cedef654fccc4a4d8\nMTIME: 1000\n" +
		"PATH: " + pkgPath + "\nSIZE: 3\n"
)

// system has PKGDIR with foo-1 and its index.
func system(t *testing.T, content string) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "PKGDIR=\""+pkgdir+"\"\n")
	tree.File(path.Join(pkgdir, "Packages"), index)
	tree.File(path.Join(pkgdir, pkgPath), content)

	when := time.Unix(1000, 0)

	err := os.Chtimes(filepath.Join(tree.Dir, pkgdir, pkgPath), when, when)
	if err != nil {
		t.Fatal(err)
	}

	return tree
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), args, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestBinpkgCheck(t *testing.T) {
	t.Parallel()

	tree := system(t, "foo")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "--checksums")
	if status != cli.ExitOK || stdout != "" ||
		stderr != "glus binpkg-check: 0 problems in "+pkgdir+", of 1 binary package and 1 entry of the index\n" {
		t.Fatalf("binpkg-check = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	tree.File(path.Join(pkgdir, pkgPath+".old"), "a copy")

	// The tree of another binary host, copied with its index, is one problem, and emaint indexes none of it.
	tree.File(path.Join(pkgdir, "old-host", "Packages"), "PACKAGES: 1\n")
	tree.File(path.Join(pkgdir, "old-host", pkgPath), "foo")
	// Nor a package where Portage does not look for it.
	tree.File(path.Join(pkgdir, "backup", pkgPath),
		string(ecleantest.Xpak(map[string]string{"CATEGORY": category, "PF": "foo-1"})))

	status, stdout, stderr = run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || stdout != pkgdir+"/"+pkgPath+".old: neither a binary package nor the index\n"+
		pkgdir+"/backup/"+pkgPath+": the index does not describe it, and Portage does not index it there, "+
		"outside the directory of its category or under another name than its version\n"+
		pkgdir+"/old-host: a tree with its own index and 1 binary package, as another binary host copied here: "+
		"Portage indexes none of them, as they lie outside the directories of their categories\n" ||
		stderr != "glus binpkg-check: 3 problems in "+pkgdir+", of 2 binary packages and 1 entry of the index\n" {
		t.Fatalf("binpkg-check with a stray file, a misplaced package and a nested tree = %d, stdout %q, stderr %q",
			status, stdout, stderr)
	}

	tree = system(t, "bar")

	// emaint compares the size and the time alone: a corrupt package is to be built again.
	status, stdout, stderr = run(t, rootFlag, tree.Dir, "--checksums")
	if status != cli.ExitFound || !strings.HasPrefix(stdout, pkgdir+"/"+pkgPath+": its MD5 is ") ||
		stderr != "glus binpkg-check: 1 problem in "+pkgdir+", of 1 binary package and 1 entry of the index\n" {
		t.Fatalf("binpkg-check of a corrupt package = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	// An outdated entry is what emaint brings up to date.
	tree = system(t, "foo")
	tree.File(path.Join(pkgdir, pkgPath), "food")

	_, _, stderr = run(t, rootFlag, tree.Dir)
	if !strings.HasSuffix(stderr, "glus binpkg-check: emaint binhost --fix brings the index up to date\n") {
		t.Fatalf("binpkg-check of an outdated entry: stderr %q", stderr)
	}
}

func TestBinpkgCheckAsJSON(t *testing.T) {
	t.Parallel()

	tree := system(t, "foo")
	tree.File(path.Join(pkgdir, "app-misc/bar-1.tbz2"),
		string(ecleantest.Xpak(map[string]string{"CATEGORY": category, "PF": "bar-1"})))

	status, stdout, _ := run(t, rootFlag, tree.Dir, "--json")
	if status != cli.ExitFound || stdout != `{"pkgdir":"`+pkgdir+`","problems":[{"path":"app-misc/bar-1.tbz2",`+
		`"kind":"unindexed","reason":"the index does not describe it"}],"unread":[],"packages":2,"entries":1}`+"\n" {
		t.Fatalf("binpkg-check --json = %d, stdout %q", status, stdout)
	}

	if os.Geteuid() == 0 {
		return
	}

	err := os.Chmod(filepath.Join(tree.Dir, pkgdir, pkgPath), 0)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, _ = run(t, rootFlag, tree.Dir, "--json", "--checksums")

	var got report

	err = json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitIncomplete || err != nil || len(got.Unread) != 1 {
		t.Fatalf("binpkg-check of an unreadable package = %d, stdout %q: %v", status, stdout, err)
	}

	status, _, stderr := run(t, rootFlag, tree.Dir, "--checksums")
	if status != cli.ExitIncomplete || !strings.HasPrefix(stderr, "glus binpkg-check: "+pkgPath+": ") {
		t.Fatalf("binpkg-check of an unreadable package = %d, stderr %q", status, stderr)
	}
}

// The accounts of the group portage choose the names of PKGDIR, and what its index says.
func TestTheNameOfAnUnreadPackageDoesNotCommandTheTerminal(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}

	const hostile = "app-misc/foo\x1b[2J-1.tbz2"

	tree := system(t, "foo")
	tree.File(path.Join(pkgdir, "Packages"), strings.ReplaceAll(index, pkgPath, hostile))

	// The package of the index, with its time.
	name := filepath.Join(tree.Dir, pkgdir, hostile)

	err := errors.Join(os.Rename(filepath.Join(tree.Dir, pkgdir, pkgPath), name), os.Chmod(name, 0))
	if err != nil {
		t.Fatal(err)
	}

	_, _, stderr := run(t, rootFlag, tree.Dir, "--checksums")
	if want := `glus binpkg-check: $'app-misc/foo\x1b[2J-1.tbz2: `; !strings.HasPrefix(stderr, want) ||
		strings.Contains(stderr, "\x1b") {
		t.Fatalf("binpkg-check of an unreadable package: stderr %q; want %q", stderr, want)
	}
}

func TestBinpkgCheckRefusesAPkgdirThatIsNotMounted(t *testing.T) {
	t.Parallel()

	tree := system(t, "foo")
	tree.File("/etc/fstab", "server:/var/cache/binpkgs "+pkgdir+" nfs noauto 0 0\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || stdout != "" ||
		stderr != "glus binpkg-check: "+pkgdir+" "+fstab.ErrNotMounted.Error()+"\n" {
		t.Fatalf("binpkg-check with PKGDIR not mounted = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestBinpkgCheckUsage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		message string
		args    []string
	}{
		{args: []string{"check"}, message: "glus binpkg-check: unexpected argument check\n\nusage: glus binpkg-check "},
		{args: []string{"--bogus"}, message: "glus binpkg-check: flag provided but not defined: -bogus\n"},
		{args: []string{rootFlag, "/nonexistent/glus"}, message: "glus binpkg-check: "},
	} {
		status, stdout, stderr := run(t, test.args...)
		if status != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, test.message) {
			t.Errorf("binpkg-check %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr,
				test.message)
		}
	}

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "PKGDIR=\"/\"\n")

	status, _, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || !strings.HasPrefix(stderr, "glus binpkg-check: ") {
		t.Fatalf("binpkg-check of PKGDIR=/ = %d, stderr %q", status, stderr)
	}

	status, stdout, _ := run(t, "--help")
	if status != cli.ExitOK || !strings.HasPrefix(stdout, "usage: glus binpkg-check ") {
		t.Fatalf("binpkg-check --help = %d, stdout %q", status, stdout)
	}
}

func restrict(t *testing.T, name string, mode os.FileMode) {
	t.Helper()

	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Chmod(name, mode)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		restoreErr := os.Chmod(name, info.Mode().Perm())
		if restoreErr != nil {
			t.Error(restoreErr)
		}
	})
}

func TestIncompletePackageChecks(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}

	for _, test := range []struct {
		name, block, unread string
		mode                os.FileMode
		indexed             bool
	}{
		{"searchable directory", category, pkgPath, 0o100, true},
		{"unlisted directory", category, category, 0, false},
		{"unreadable directory entry", category, pkgPath, 0o400, false},
		{"unreadable metadata", pkgPath, pkgPath, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tree := system(t, "foo")
			if !test.indexed {
				tree.File(path.Join(pkgdir, "Packages"), "PACKAGES: 0\nVERSION: 0\n")
			}

			restrict(t, filepath.Join(tree.Dir, pkgdir, test.block), test.mode)

			status, stdout, stderr := run(t, rootFlag, tree.Dir, "--json")

			var got report

			err := json.Unmarshal([]byte(stdout), &got)
			if status != cli.ExitIncomplete || stderr != "" || err != nil || len(got.Problems) != 0 ||
				len(got.Unread) != 1 || !strings.HasPrefix(got.Unread[0], test.unread+": ") ||
				strings.Contains(got.Unread[0], tree.Dir) {
				t.Errorf("binpkg-check --json = %d, stdout %q, stderr %q, %v", status, stdout, stderr, err)
			}
		})
	}
}

func TestNestedPackagesAreReportedOnce(t *testing.T) {
	t.Parallel()

	tree := system(t, "foo")
	tree.File(path.Join(pkgdir, category+"/Packages"), index)

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "--json")

	var got report

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitFound || err != nil || stderr != "" || len(got.Problems) != 1 ||
		got.Problems[0].Kind != "nested" || got.Problems[0].Path != category || len(got.Unread) != 0 ||
		got.Packages != 0 || got.Entries != 1 {
		t.Errorf("binpkg-check --json = %d, stdout %q, stderr %q, %v", status, stdout, stderr, err)
	}
}

func TestIndexFieldsAreQuotedForTheTerminal(t *testing.T) {
	t.Parallel()

	tree := system(t, "foo")
	tree.File(path.Join(pkgdir, "Packages"), strings.Replace(index, "SIZE: 3", "SIZE: 3\r", 1))

	status, stdout, _ := run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || strings.Contains(stdout, "\r") || !strings.Contains(stdout, `3\x0d bytes`) {
		t.Errorf("binpkg-check = %d, stdout %q", status, stdout)
	}

	status, stdout, _ = run(t, rootFlag, tree.Dir, "--json")
	if status != cli.ExitFound || !strings.Contains(stdout, `3\r bytes`) {
		t.Errorf("binpkg-check --json = %d, stdout %q", status, stdout)
	}
}

func TestCompressedIndexWithoutItsSource(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "PKGDIR=\""+pkgdir+"\"\n")
	tree.File(path.Join(pkgdir, "Packages.gz"), "compressed")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "--json")
	if status != cli.ExitFound || stderr != "" || !strings.Contains(stdout, `"path":"Packages","kind":"index"`) {
		t.Errorf("binpkg-check --json = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestLinkedIndexes(t *testing.T) {
	t.Parallel()

	tree := system(t, "foo")
	file := path.Join(pkgdir, "Packages")

	err := os.Rename(filepath.Join(tree.Dir, file), filepath.Join(tree.Dir, "current"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, tree.Dir, file, "/current")

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitOK || stdout != "" {
		t.Errorf("binpkg-check with a linked index = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	tree.File("/old.gz", "compressed")
	vdbtest.Link(t, tree.Dir, file+".gz", "/old.gz")

	when := time.Unix(1000, 0)

	err = os.Chtimes(filepath.Join(tree.Dir, "old.gz"), when, when)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, "--json")
	if status != cli.ExitFound || stderr != "" || !strings.Contains(stdout, `"path":"Packages.gz","kind":"index"`) {
		t.Errorf("binpkg-check with linked indexes = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}
