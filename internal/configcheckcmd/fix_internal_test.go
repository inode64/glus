package configcheckcmd

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	useFile = "/etc/portage/package.use"
	// unfixed is a package.use whose lines of bar join in one, with ssl once and without gone, which no version of
	// bar declares.
	unfixed = "app-misc/bar ssl gone\napp-misc/bar ssl\n"
	fixed   = "app-misc/bar ssl\n"
	diffArg = "--diff"
	fixArg  = "--fix"
)

// TestDiffThenFix holds --diff and --fix to a package.use to fix: --diff shows the change and why, and changes
// nothing; --fix writes it with the mode of the file, after a copy of the file; then there is nothing to fix.
func TestDiffThenFix(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(useFile, unfixed)

	err := os.Chmod(filepath.Join(tree.Dir, useFile), 0o400)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := run(t, rootFlag, tree.Dir, diffArg)

	want := "--- " + useFile + "\n+++ " + useFile + "\n@@ -1,2 +1 @@\n-app-misc/bar ssl gone\n app-misc/bar ssl\n" +
		useFile + ":1: app-misc/bar ssl: repeated on line 2\n" + useFile +
		":1: app-misc/bar gone: no version it matches has the USE flag gone: app-misc/bar-1::gentoo\n"
	if status != cli.ExitFound || stdout != want || stderr != "glus config-check: 1 file to fix\n" ||
		read(t, tree, useFile) != unfixed {
		t.Fatalf("--diff = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, fixArg)
	if status != cli.ExitOK || stdout != want || read(t, tree, useFile) != fixed ||
		!strings.HasPrefix(stderr, "glus config-check: fixed 1 of 1 file to fix; the files before the fix are in "+
			backupPrefix) {
		t.Fatalf("--fix = %d, stdout %q, stderr %q, file %q", status, stdout, stderr, read(t, tree, useFile))
	}

	_, stamp, _ := strings.Cut(stderr, backupPrefix)
	backup := backupPrefix + strings.TrimSuffix(stamp, "\n")

	if read(t, tree, backup+"/package.use") != unfixed || mode(t, tree, useFile) != 0o400 {
		t.Fatalf("copy %s holds %q, mode %v", backup, read(t, tree, backup+"/package.use"),
			mode(t, tree, useFile))
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, diffArg)
	if status != cli.ExitOK || stdout != "" || stderr != "glus config-check: 0 files to fix\n" {
		t.Fatalf("--diff after --fix = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// TestFixAsJSON holds --diff --json to each file, with its diff and why it takes each value away.
func TestFixAsJSON(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(useFile, unfixed)

	status, stdout, stderr := run(t, rootFlag, tree.Dir, diffArg, "--json")

	var got fixReport

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitFound || err != nil || stderr != "" {
		t.Fatalf("--diff --json = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	index := len(got.Files) - 1
	if got.Backup != "" || index < 0 || got.Files[index].File != useFile || got.Files[index].Written ||
		!strings.HasPrefix(got.Files[index].Diff, "--- "+useFile) || len(got.Files[index].Findings) != 2 ||
		got.Files[index].Findings[1].Kind != "unused" {
		t.Fatalf("--diff --json = %+v", got)
	}
}

// TestFixLeavesLinksAndReadonlyFiles holds --fix to the files it must leave: a link, and those of config_readonly,
// which it tells.
func TestFixLeavesLinksAndReadonlyFiles(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/portage/package.use/10_shared.conf", unfixed)
	tree.File("/srv/local.conf", unfixed)
	vdbtest.Link(t, tree.Dir, "/etc/portage/package.use/99_local.conf", "/srv/local.conf")
	tree.File("/etc/portage/glus.yml", "config_readonly:\n  - /etc/portage/package.use/1*\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, fixArg)
	if status != cli.ExitOK || stdout != "" ||
		!strings.Contains(stderr, "99_local.conf left as it is: "+errLink.Error()+"\n") ||
		!strings.Contains(stderr, "10_shared.conf left as it is: matches config_readonly "+
			"/etc/portage/package.use/1* of glus.yml\n") ||
		read(t, tree, "/etc/portage/package.use/10_shared.conf") != unfixed ||
		read(t, tree, "/srv/local.conf") != unfixed {
		t.Fatalf("--fix = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// TestReviewTellsTheFormat holds the review to a file that is not as --fix writes it, which d does not delete.
func TestReviewTellsTheFormat(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/portage/package.accept_keywords", "=app-misc/foo-2\napp-misc/bar\n")

	list := screenOf(t, tree)

	found := list.review.Findings[len(list.review.Findings)-1]
	if found.Kind != "format" || found.Line != 1 || found.Entry != "=app-misc/foo-2" {
		t.Fatalf("findings %+v", list.review.Findings)
	}

	list.cursor = len(list.review.Findings) - 1
	press(t, list, "d")

	if list.status != "not deleted: glus config-check --fix rewrites the file" ||
		content(t, tree) != "=app-misc/foo-2\napp-misc/bar\n" {
		t.Fatalf("after d: status %q, file %q", list.status, content(t, tree))
	}
}

// TestFixRefusesUninstalled holds config-check to --uninstalled, which does not go with --diff or --fix.
func TestFixRefusesUninstalled(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir, diffArg, "--uninstalled")
	if status != cli.ExitUsage || stdout != "" ||
		!strings.HasPrefix(stderr, "glus config-check: "+errFixUninstalled.Error()+"\n") {
		t.Fatalf("--diff --uninstalled = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func read(t *testing.T, tree *portagetest.Tree, name string) string {
	t.Helper()

	data, err := tree.Root().ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func mode(t *testing.T, tree *portagetest.Tree, name string) fs.FileMode {
	t.Helper()

	info, err := tree.Root().Lstat(name)
	if err != nil {
		t.Fatal(err)
	}

	return info.Mode().Perm()
}
