package configcheckcmd

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	useFile    = "/etc/portage/package.use"
	makeConf   = "/etc/portage/make.conf"
	defaultSSL = "+ssl"
	// unfixed is a package.use whose lines of bar join in one, with ssl once and without gone, which no version of
	// bar declares.
	unfixed = "app-misc/bar ssl gone\napp-misc/bar ssl\n"
	fixed   = "app-misc/bar ssl\n"
	diffArg = "--diff"
	fixArg  = "--fix"
	// sharedUse is a directory of package.use.
	sharedUse = "/etc/portage/package.use/10_shared"
	// readers is the access control list that setfacl -m u:4242:r gives a file of mode 0600.
	readers = "\x02\x00\x00\x00" +
		"\x01\x00\x06\x00\xff\xff\xff\xff" +
		"\x02\x00\x04\x00\x92\x10\x00\x00" +
		"\x04\x00\x00\x00\xff\xff\xff\xff" +
		"\x10\x00\x04\x00\xff\xff\xff\xff" +
		"\x20\x00\x00\x00\xff\xff\xff\xff"
)

// TestDiffThenFix holds --diff and --fix to a package.use to fix: --diff shows the change and why, and changes
// nothing; --fix writes it with the mode of the file, after a copy of the file; then there is nothing to fix.
func TestDiffThenFix(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(useFile, unfixed)

	chmod(t, tree, useFile, 0o400)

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

// TestFixLeavesAReadonlyFileByEachPath holds --fix to the files of config_readonly by the other path that leads to
// them, with a link among the directories of /etc/portage.
func TestFixLeavesAReadonlyFileByEachPath(t *testing.T) {
	t.Parallel()

	const words = "app-misc/foo ~amd64\napp-misc/bar ~amd64\n"

	for _, name := range []string{"/etc/portage/package.keywords", accepted} {
		tree := system(t)
		tree.File("/etc/portage/package.keywords/shared", words)

		err := os.Remove(filepath.Join(tree.Dir, accepted))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, tree.Dir, accepted, "package.keywords")
		tree.File("/etc/portage/glus.yml", "config_readonly:\n  - "+name+"/*\n")

		status, stdout, stderr := run(t, rootFlag, tree.Dir, fixArg)
		if status != cli.ExitOK || !strings.Contains(stderr, "shared left as it is: matches config_readonly") ||
			read(t, tree, "/etc/portage/package.keywords/shared") != words {
			t.Errorf("--fix with %s in config_readonly = %d, stdout %q, stderr %q", name, status, stdout, stderr)
		}
	}
}

// TestFixJudgesWithTheFilesItCannotChange holds --fix to the USE of a package whose flags two files set apart, when the
// first cannot be read as text or written: the second is judged with that one as it stays.
func TestFixJudgesWithTheFilesItCannotChange(t *testing.T) {
	t.Parallel()

	tree := system(t)
	assertSecondStays(t, tree, "# Configuraci\xf3n.\n", errNotText.Error())

	if os.Geteuid() == 0 {
		t.Skip("root writes in any directory")
	}

	chmod(t, tree, sharedUse, 0o500)
	t.Cleanup(func() { chmod(t, tree, sharedUse, 0o700) })
	assertSecondStays(t, tree, "# Shared.\n", "its directory cannot be written: "+syscall.EACCES.Error())
}

// assertSecondStays fixes tree with a flag that two files set apart, the first with comment, which is left for reason.
func assertSecondStays(t *testing.T, tree *portagetest.Tree, comment, reason string) {
	t.Helper()

	const local = "/etc/portage/package.use/90_local"

	shared := sharedUse + "/use"

	tree.Ebuild(portagetest.Main, "app-misc/baz-1", map[string]string{keywords: stable, iuse: defaultSSL})
	tree.File(shared, comment+"app-misc/baz -ssl\n")
	tree.File(local, "app-misc/baz ssl\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, fixArg)
	if status != cli.ExitOK || stdout != "" || !strings.Contains(stderr, shared+" left as it is: "+reason+"\n") ||
		read(t, tree, local) != "app-misc/baz ssl\n" {
		t.Fatalf("--fix = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// TestFixWritesAllOrNothing holds --fix to the files as they were, when one of them cannot be written: each is judged
// with the others as the fix leaves them.
func TestFixWritesAllOrNothing(t *testing.T) {
	t.Parallel()

	tree := system(t)
	// The name of the file fits in the directory, and that of the new file that takes its place does not.
	long := "/etc/portage/package.use/90_" + strings.Repeat("x", 245)

	tree.File(sharedUse, unfixed)
	tree.File(long, unfixed)

	status, _, stderr := run(t, rootFlag, tree.Dir, fixArg)
	if status != cli.ExitFound || !strings.Contains(stderr, "10_shared left as it is: write ") ||
		!strings.HasSuffix(stderr, "glus config-check: fixed 0 of 2 files to fix\n") ||
		read(t, tree, sharedUse) != unfixed || read(t, tree, long) != unfixed {
		t.Fatalf("--fix = %d, stderr %q, first file %q", status, stderr,
			read(t, tree, sharedUse))
	}

	copies, err := filepath.Glob(filepath.Join(tree.Dir, backupPrefix) + "*")
	if err != nil || len(copies) != 0 {
		t.Fatalf("copies of the files before no fix: %q, %v", copies, err)
	}
}

// TestFixLeavesAllWhenOneChanged holds --fix to the files as they are, when another hand changed one since the review.
func TestFixLeavesAllWhenOneChanged(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(useFile, unfixed)
	tree.File(unmask, "app-misc/bar\n")

	fixes := []config.FileFix{
		{File: useFile, Before: unfixed, After: fixed, Kept: "", Findings: nil, Notes: nil, Unread: nil},
		{File: unmask, Before: "app-misc/foo\n", After: "", Kept: "", Findings: nil, Notes: nil, Unread: nil},
	}
	out := newFixReport(fixes, nil)
	write(tree.Root(), fixes, &out)

	for _, file := range out.Files {
		if file.Written || file.Kept != unmask+" "+errChanged.Error() {
			t.Errorf("%s: written %v, kept %q", file.File, file.Written, file.Kept)
		}
	}

	if out.Backup != "" || read(t, tree, useFile) != unfixed || read(t, tree, unmask) != "app-misc/bar\n" {
		t.Errorf("backup %q, files %q and %q", out.Backup, read(t, tree, useFile), read(t, tree, unmask))
	}
}

// TestFixTellsTheEbuildsItCannotRead holds --diff and --fix to the ebuilds of the packages that the files name whose
// metadata cannot be read, once each, and not to those of other packages.
func TestFixTellsTheEbuildsItCannotRead(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.Ebuild(portagetest.Main, "app-misc/baz-1", nil)
	tree.Ebuild(portagetest.Main, "app-misc/other-1", nil)
	tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\n")
	tree.File(makeConf, "USE=\"ssl\"\n")
	tree.File(accepted, "app-misc/baz ~amd64\n")
	tree.File(useFile, "app-misc/bar ssl\napp-misc/baz ssl\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, diffArg, "--json")

	var got fixReport

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitIncomplete || err != nil || stderr != "" || len(got.Problems) != 1 ||
		!strings.HasPrefix(got.Problems[0], "app-misc/baz-1::gentoo: ") {
		t.Fatalf("--diff --json = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	status, _, stderr = run(t, rootFlag, tree.Dir, fixArg)
	if status != cli.ExitIncomplete || !strings.Contains(stderr, "glus config-check: "+got.Problems[0]+"\n") {
		t.Fatalf("--fix = %d, stderr %q", status, stderr)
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

// TestDeleteLeavesALineOfMoreFlags holds d to the lines that hold more than the flag of their finding, in package.use
// and in make.conf, which it does not delete, and to one that holds that flag alone, which it does.
func TestDeleteLeavesALineOfMoreFlags(t *testing.T) {
	t.Parallel()

	const (
		more = "app-misc/qux opus x264\n"
		list = "USE=\"gone\"\n"
	)

	tree := system(t)
	tree.File(accepted, left)
	tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\n")
	tree.Ebuild(portagetest.Main, "app-misc/baz-1", map[string]string{keywords: stable, iuse: defaultSSL})
	tree.Ebuild(portagetest.Main, "app-misc/qux-1", map[string]string{keywords: stable, iuse: "+opus x264"})
	tree.File(useFile, "app-misc/baz ssl\n"+more)
	tree.File(makeConf, list)

	shown := screenOf(t, tree)

	const kept = "not deleted: glus config-check --fix takes away this flag of the line alone"

	for _, test := range []struct{ entry, status string }{
		{entry: "app-misc/qux opus", status: kept},
		{entry: "USE gone", status: kept},
		{entry: "app-misc/baz ssl", status: "deleted " + useFile + ":1: app-misc/baz ssl"},
	} {
		shown.cursor = slices.IndexFunc(shown.review.Findings, func(found config.Finding) bool {
			return found.Entry == test.entry
		})
		press(t, shown, "d")

		if shown.status != test.status {
			t.Errorf("d on %s: status %q; want %q", test.entry, shown.status, test.status)
		}
	}

	if read(t, tree, useFile) != more || read(t, tree, makeConf) != list {
		t.Errorf("after d: %q, %q", read(t, tree, useFile), read(t, tree, makeConf))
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

func chmod(t *testing.T, tree *portagetest.Tree, name string, mode fs.FileMode) {
	t.Helper()

	err := os.Chmod(filepath.Join(tree.Dir, name), mode)
	if err != nil {
		t.Fatal(err)
	}
}

func mode(t *testing.T, tree *portagetest.Tree, name string) fs.FileMode {
	t.Helper()

	info, err := tree.Root().Lstat(name)
	if err != nil {
		t.Fatal(err)
	}

	return info.Mode().Perm()
}

// TestFixKeepsWhatAnAbsentRepositoryMayUse has a flag that only an ebuild of an overlay declares, and --fix run while
// the overlay that repos.conf names is not there: its directory is missing, as after a sync that failed, or is the
// empty one of a mount point. What its ebuilds declare is then unknown, so the flag stays in package.use and in
// make.conf, and the status and the messages tell of the overlay.
func TestFixKeepsWhatAnAbsentRepositoryMayUse(t *testing.T) {
	t.Parallel()

	const (
		overlay  = "overlay"
		location = "/var/db/repos/" + overlay
		conf     = "USE=\"gone ssl\"\n"
		rule     = "app-misc/bar gone\n"
	)

	for name, mountPoint := range map[string]bool{"missing": false, "empty": true} {
		tree := system(t)
		tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\n")
		tree.Repo(overlay, location, portagetest.Main)
		tree.Ebuild(overlay, "app-misc/bar-2", map[string]string{"KEYWORDS": "amd64", "IUSE": "gone"})
		tree.File(useFile, rule)
		tree.File(makeConf, conf)

		dir := filepath.Join(tree.Dir, location)

		err := os.RemoveAll(dir)
		if err == nil && mountPoint {
			err = os.Mkdir(dir, 0o750)
		}

		if err != nil {
			t.Fatal(err)
		}

		status, stdout, stderr := run(t, rootFlag, tree.Dir, fixArg)
		if read(t, tree, useFile) != rule || read(t, tree, makeConf) != conf {
			t.Errorf("%s: --fix leaves %q and %q; want them as they were\n%s", name, read(t, tree, useFile),
				read(t, tree, makeConf), stdout)
		}

		if status != cli.ExitIncomplete || !strings.Contains(stderr, "glus config-check: repository "+overlay+": ") {
			t.Errorf("%s: --fix = %d, stderr %q; want %d and the overlay", name, status, stderr,
				cli.ExitIncomplete)
		}
	}
}

// openToOne gives the file name the list readers, or skips the test where the file system takes none.
func openToOne(t *testing.T, name string) {
	t.Helper()

	err := unix.Setxattr(name, "system.posix_acl_access", []byte(readers), 0)
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("the file system of the test takes no access control lists")
	}

	if err != nil {
		t.Fatal(err)
	}
}

// checkList checks that the file name has the list readers.
func checkList(t *testing.T, name string) {
	t.Helper()

	list, err := atomicfile.AccessList(name)
	if err != nil || list != readers {
		t.Errorf("%s has the list %q, %v; want the one that it had", name, list, err)
	}
}

// Trigger: a file with an access control list that is saved twice in the editor. The first save puts a new file in
// its place, which the second did not take for the one opened: it dropped the list and kept the mode, which shows as
// the permissions of the group what the list gives to another account.
func TestTheSecondSaveKeepsTheAccessControlList(t *testing.T) {
	t.Parallel()

	tree := system(t)
	name := filepath.Join(tree.Dir, accepted)
	openToOne(t, name)

	list := screenOf(t, tree)
	press(t, list, tui.KeyEnter, "#", tui.KeySave)
	checkList(t, name)

	press(t, list, "#", tui.KeySave)
	checkList(t, name)
}

// Trigger: --fix writes a file with an access control list and cannot write the next one, so it takes the first back.
func TestTakingBackAFixKeepsTheAccessControlList(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(useFile, "before\n")

	name := filepath.Join(tree.Dir, useFile)
	openToOne(t, name)

	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}

	var (
		out          fixReport
		fixed, wrong fixedFile
	)

	out.Files = make([]fileFix, 2)
	fixed.item.Before, fixed.item.After, fixed.info, fixed.host = "before\n", "after\n", info, name
	wrong.info, wrong.host, wrong.index = info, filepath.Join(name, "gone"), 1

	err = replace([]fixedFile{fixed, wrong}, &out)
	if err == nil {
		t.Fatal("replace() wrote a file below another one")
	}

	if content := read(t, tree, useFile); content != "before\n" {
		t.Errorf("the file holds %q; want it as it was", content)
	}

	checkList(t, name)
}

// TestFixKeepsWhatAnUnreadFileMayUndo has a shared file of package.use that is a link to a file system that is not
// mounted, or that cannot be read, and that takes away a flag that a local file gives back. Without the shared file
// the flag of the local one seems needless, as the ebuild enables it: a fix that takes it away disables the flag once
// the shared file is there again. So the flag stays, and the status and the messages tell of the file.
func TestFixKeepsWhatAnUnreadFileMayUndo(t *testing.T) {
	t.Parallel()

	const (
		local  = "/etc/portage/package.use/local"
		shared = "/etc/portage/package.use/00-shared"
		flag   = "ssl"
		rule   = "app-misc/bar " + flag + "\n"
		conf   = "USE=\"" + flag + "\"\n"
	)

	for name, target := range map[string]string{
		"file away":        "/mnt/shared/package.use",
		"unreadable file":  shared,
		"unreadable files": "/etc/portage/package.use/00-shared/x",
	} {
		tree := system(t)
		tree.Ebuild(portagetest.Main, "app-misc/bar-3", map[string]string{keywords: stable, iuse: "+" + flag})

		err := os.RemoveAll(filepath.Join(tree.Dir, useFile))
		if err != nil {
			t.Fatal(err)
		}

		tree.File(local, rule)
		tree.File(makeConf, conf)

		err = os.Symlink(target, filepath.Join(tree.Dir, shared))
		if err != nil {
			t.Fatal(err)
		}

		for _, args := range [][]string{{rootFlag, tree.Dir}, {rootFlag, tree.Dir, fixArg}} {
			status, stdout, stderr := run(t, args...)
			if status != cli.ExitIncomplete || !strings.Contains(stderr, "incomplete: read "+shared) {
				t.Errorf("%s: %q = %d, stderr %q; want %d and the file", name, args, status, stderr,
					cli.ExitIncomplete)
			}

			if read(t, tree, local) != rule || read(t, tree, makeConf) != conf {
				t.Errorf("%s: %q leaves %q and %q; want them as they were\n%s", name, args, read(t, tree, local),
					read(t, tree, makeConf), stdout)
			}
		}
	}
}

func TestConfigReadonlyProtectsSymlinkedFileGlobAndStaysInsideRoot(t *testing.T) {
	t.Parallel()

	t.Run("symlinked file", func(t *testing.T) {
		t.Parallel()

		tree := system(t)
		tree.File("/etc/portage/package.keywords", "app-misc/foo ~amd64\napp-misc/foo ~amd64\n")

		err := os.Remove(filepath.Join(tree.Dir, accepted))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, tree.Dir, accepted, "package.keywords")
		tree.File("/etc/portage/glus.yml", "config_readonly:\n  - "+accepted+"\n")

		status, _, stderr := run(t, rootFlag, tree.Dir, fixArg)
		if status != cli.ExitOK || !strings.Contains(stderr, "matches config_readonly") {
			t.Fatalf("symlinked file fix = %d, stderr %q; want kept", status, stderr)
		}
	})

	t.Run("glob under symlinked directory", func(t *testing.T) {
		t.Parallel()

		tree := system(t)

		err := os.Remove(filepath.Join(tree.Dir, accepted))
		if err != nil {
			t.Fatal(err)
		}

		tree.File("/etc/portage/package.keywords/10_shared/foo", "app-misc/foo ~amd64\napp-misc/foo ~amd64\n")
		vdbtest.Link(t, tree.Dir, accepted, "package.keywords")
		tree.File("/etc/portage/glus.yml", "config_readonly:\n  - "+accepted+"/[0-8]*/*\n")

		status, _, stderr := run(t, rootFlag, tree.Dir, fixArg)
		if status != cli.ExitOK || !strings.Contains(stderr, "matches config_readonly") {
			t.Fatalf("glob under symlinked dir fix = %d, stderr %q; want kept", status, stderr)
		}
	})

	t.Run("glus.yml absolute symlink stays inside root", func(t *testing.T) {
		t.Parallel()

		tree := system(t)
		tree.File(useFile, unfixed)
		tree.File("/etc/portage/shared.yml", "config_readonly:\n  - "+useFile+"\n")
		vdbtest.Link(t, tree.Dir, "/etc/portage/glus.yml", "/etc/portage/shared.yml")

		status, _, stderr := run(t, rootFlag, tree.Dir, fixArg)
		if status != cli.ExitOK || !strings.Contains(stderr, "matches config_readonly") {
			t.Fatalf("root-relative glus.yml link = %d, stderr %q; want kept", status, stderr)
		}
	})
}

func TestReviewReportsUnreadEbuildsFromFix(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\n")
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywords: stable, iuse: "ssl"})
	tree.File("/etc/portage/repos.conf/overlay.conf", "[missing]\nlocation = /var/db/repos/missing\n")
	tree.File(makeConf, "USE=\"ssl\"\n")

	for _, args := range [][]string{{rootFlag, tree.Dir}, {rootFlag, tree.Dir, diffArg}} {
		status, _, stderr := run(t, args...)
		if status != cli.ExitIncomplete || !strings.Contains(stderr, "/var/db/repos/missing") {
			t.Fatalf("%q with absent repo and make.conf = %d, stderr %q; want %d",
				args, status, stderr, cli.ExitIncomplete)
		}
	}
}

func TestSkipperDoesNotRepeatFilename(t *testing.T) {
	t.Parallel()

	tree := system(t)
	vdbtest.Link(t, tree.Dir, "/etc/portage/loop", "/etc/portage/loop")

	const target = "/etc/portage/loop/file"

	reason, skip := skipper(tree.Root(), nil, false)(target)
	if !skip || strings.HasPrefix(reason, target+":") {
		t.Fatalf("skipper(%s) = %q, %v; want skipped without duplicate filename prefix", target, reason, skip)
	}
}
