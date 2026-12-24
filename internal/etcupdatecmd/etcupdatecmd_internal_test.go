package etcupdatecmd

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rows       = 12
	columns    = 120
	mConf      = "/etc/m.conf"
	newConf    = "/etc/sub/new.conf"
	rootFlag   = "--root"
	listFlag   = "--list"
	preenFlag  = "--preen"
	mUpdate    = "/etc/._cfg0000_m.conf"
	newUpdate  = "/etc/sub/._cfg0000_new.conf"
	maskedConf = "/etc/env.d/99x"
	maskedLine = "X=1\n"
	aConf      = "/etc/a.conf"
	aLine      = "a=1\n"
	aComment   = "# a comment\na=1\n"
	newLine    = "new\n"
)

func numbered(from, to int) string {
	lines := make([]string, 0, to-from+1)
	for number := from; number <= to; number++ {
		lines = append(lines, fmt.Sprintf("line %d\n", number))
	}

	return strings.Join(lines, "")
}

// twenty is 20 numbered lines.
func twenty() string {
	return numbered(1, 20)
}

// itsUpdate is twenty with three blocks changed: line 2, a line inserted after line 9, line 18 removed.
func itsUpdate() string {
	return "line 1\nline two\n" + numbered(3, 9) + "inserted\n" + numbered(10, 17) + numbered(19, 20)
}

// system is a Gentoo system with an update of each kind: one that changes a comment alone, one below
// CONFIG_PROTECT_MASK, one with three blocks and a new file.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/usr/share/portage/config/make.globals", "CONFIG_PROTECT=\"/etc\"\nCONFIG_PROTECT_MASK=\"/etc/env.d\"\n")

	for name, content := range map[string]string{
		aConf: aLine, "/etc/._cfg0000_a.conf": aComment,
		maskedConf: maskedLine, "/etc/env.d/._cfg0000_99x": "X=2\n",
		mConf: twenty(), mUpdate: itsUpdate(),
		newUpdate: newLine,
	} {
		tree.File(name, content)
	}

	return tree
}

func read(t *testing.T, tree *portagetest.Tree, name string) string {
	t.Helper()

	content, err := tree.Root().ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func exists(tree *portagetest.Tree, name string) bool {
	_, err := os.Lstat(filepath.Join(tree.Dir, name))

	return err == nil
}

func TestParseRejectsWhatDoesNotGoTogether(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{preenFlag, listFlag}, {"--no-automerge", "-p"}, {"--no-automerge", "-l"}, {"--bogus"},
	} {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), args, &stdout, &stderr)
		if status != cli.ExitUsage || !strings.Contains(stderr.String(), "usage: glus etc-update") {
			t.Errorf("Run(%q) = %d, stderr %q", args, status, stderr.String())
		}
	}

	_, err := parse([]string{"-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Errorf("parse(-h) = %v; want ErrHelp", err)
	}

	// A relative path would be taken from the root, not from the current directory.
	_, err = parse([]string{"-l", "ssh"})
	if !errors.Is(err, errUsage) {
		t.Errorf("parse(ssh) = %v; want a usage error", err)
	}

	opts, err := parse([]string{"/etc/a", "-l", "/etc/b", rootFlag, "/srv"})
	if err != nil || !opts.list || opts.root != "/srv" || strings.Join(opts.paths, " ") != "/etc/a /etc/b" {
		t.Errorf("parse() = %+v, %v", opts, err)
	}
}

func TestListChangesNothing(t *testing.T) {
	t.Parallel()

	tree := system(t)

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, listFlag}, &stdout, &stderr)
	want := "/etc/a.conf  changed: +1 -0 in 1 block, needs no review: only comments and blank lines change\n" +
		"/etc/env.d/99x  changed: +1 -1 in 1 block, in CONFIG_PROTECT_MASK, " +
		"needs no review: CONFIG_PROTECT_MASK covers it\n" +
		"/etc/m.conf  changed: +2 -2 in 3 blocks\n" +
		"/etc/sub/new.conf  new: new file: 1 line\n"

	if status != cli.ExitFound || stdout.String() != want || stderr.Len() > 0 {
		t.Errorf("--list = %d\n%s\nwant\n%s\nstderr %q", status, stdout.String(), want, stderr.String())
	}

	if !exists(tree, "/etc/._cfg0000_a.conf") || read(t, tree, maskedConf) != maskedLine {
		t.Error("--list merged an update")
	}
}

func TestPreenMergesWhatNeedsNoReview(t *testing.T) {
	t.Parallel()

	tree := system(t)

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, "-p"}, &stdout, &stderr)

	want := "merged /etc/a.conf without review: only comments and blank lines change\n" +
		"merged /etc/env.d/99x without review: CONFIG_PROTECT_MASK covers it\n"
	if status != cli.ExitOK || stdout.String() != want ||
		stderr.String() != "glus etc-update: 2 updates need a review: glus etc-update\n" {
		t.Errorf("--preen = %d\n%s\nstderr %q", status, stdout.String(), stderr.String())
	}

	if read(t, tree, "/etc/a.conf") != "# a comment\na=1\n" || read(t, tree, maskedConf) != "X=2\n" ||
		!exists(tree, mUpdate) || !exists(tree, newUpdate) {
		t.Error("--preen did not merge what it should, or merged more")
	}

	// Nothing left to merge: the same run succeeds and says nothing.
	stdout.Reset()
	stderr.Reset()

	status = Run(t.Context(), []string{rootFlag, tree.Dir, preenFlag, "/etc/a.conf"}, &stdout, &stderr)
	if status != cli.ExitOK || stdout.Len()+stderr.Len() > 0 {
		t.Errorf("--preen of a merged file = %d, %q, %q", status, stdout.String(), stderr.String())
	}
}

// stoppingWriter ends a run at the first line that it is given, as a SIGTERM does once an update is merged.
type stoppingWriter struct {
	stop    context.CancelFunc
	written []byte
}

func (w *stoppingWriter) Write(data []byte) (int, error) {
	w.stop()

	w.written = append(w.written, data...)

	return len(data), nil
}

func TestAStoppedRunLeavesTheOtherUpdates(t *testing.T) {
	t.Parallel()

	tree := system(t)

	opts, err := parse([]string{rootFlag, tree.Dir, preenFlag})
	if err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer

	ctx, cancel := context.WithCancel(t.Context())
	stdout := &stoppingWriter{stop: cancel, written: nil}

	status := run(ctx, opts, stdout, &stderr)
	if status != cli.ExitIncomplete || stderr.String() != "glus etc-update: read the updates: context canceled\n" ||
		string(stdout.written) != "merged /etc/a.conf without review: "+etcupdate.ReasonTrivial+"\n" {
		t.Errorf("--preen stopped = %d, stdout %q, stderr %q", status, string(stdout.written), stderr.String())
	}

	if read(t, tree, aConf) != aComment || read(t, tree, maskedConf) != maskedLine {
		t.Error("the run did not stop after its first update")
	}
}

func TestWhatCannotBeReadMakesTheRunIncomplete(t *testing.T) {
	t.Parallel()

	tree := system(t)

	err := syscall.Mkfifo(filepath.Join(tree.Dir, "etc", "._cfg0000_fifo"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, listFlag}, &stdout, &stderr)
	if status != cli.ExitIncomplete || strings.Count(stdout.String(), "\n") != 4 ||
		stderr.String() != "glus etc-update: /etc/._cfg0000_fifo: not a file or a symbolic link\n" {
		t.Errorf("--list = %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}
}

func TestBrokenConfigurationIsAUsageError(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/portage/make.conf", "CONFIG_PROTECT=\"unterminated\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, listFlag}, &stdout, &stderr)
	if status != cli.ExitUsage || !strings.Contains(stderr.String(), "make.conf") {
		t.Errorf("Run() = %d, stderr %q", status, stderr.String())
	}
}

func TestTreeThatIsNotMountedIsReportedAsSuch(t *testing.T) {
	t.Parallel()

	// The repositories, with the profile, are shared over NFS and mounted on demand: below the mount point lies
	// an empty directory, where the profile link leads nowhere.
	tree := system(t)
	tree.File("/etc/fstab", "server:/var/db/repos /var/db/repos nfs noauto 0 0\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, listFlag}, &stdout, &stderr)
	if status != cli.ExitUsage || stdout.String() != "" ||
		stderr.String() != "glus etc-update: /var/db/repos "+fstab.ErrNotMounted.Error()+"\n" {
		t.Errorf("Run() with the tree not mounted = %d, stdout %q, stderr %q", status, stdout.String(),
			stderr.String())
	}
}

// A repository that the profile does not need does not keep the updates from their review while it is not mounted.
func TestOnlyTheTreeOfTheProfileIsNeeded(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.Repo("shared", "/srv/overlay")
	tree.File("/etc/fstab", "server:/srv/overlay /srv/overlay nfs noauto 0 0\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, listFlag}, &stdout, &stderr)
	if status != cli.ExitFound || stderr.String() != "" {
		t.Errorf("Run() with another repository not mounted = %d, stderr %q", status, stderr.String())
	}
}

// interactive runs the full-screen list of the system on a scripted terminal.
func interactive(t *testing.T, tree *portagetest.Tree, term *tuitest.Console, args ...string) (int, string, string) {
	t.Helper()

	opts, err := parse(append([]string{rootFlag, tree.Dir}, args...))
	if err != nil {
		t.Fatal(err)
	}

	opts.console = term.Opener()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestInteractiveMergesForReal(t *testing.T) {
	t.Parallel()

	tree := system(t)
	// Review /etc/m.conf, take its second block, merge it; then decline to discard the new file, and accept it.
	term := tuitest.New(rows, columns, "\r", "n", " ", "m", "y", "d", "n", "a", "y", "q")

	status, stdout, stderr := interactive(t, tree, term)
	if status != cli.ExitOK || !term.Started || !term.Closed {
		t.Fatalf("run = %d, started %t, closed %t\n%s", status, term.Started, term.Closed, stderr)
	}

	if read(t, tree, mConf) != numbered(1, 9)+"inserted\n"+numbered(10, 20) || exists(tree, mUpdate) {
		t.Errorf("merged file:\n%s", read(t, tree, mConf))
	}

	if read(t, tree, newConf) != "new\n" || exists(tree, newUpdate) {
		t.Error("the new file was not accepted")
	}

	if !strings.Contains(stdout, "merged /etc/a.conf without review") ||
		stderr != "glus etc-update: accepted 1, merged in part 1, discarded 0, 0 updates left\n" {
		t.Errorf("stdout %q, stderr %q", stdout, stderr)
	}

	for _, text := range []string{"merged 1 of 3 blocks into /etc/m.conf", "cancelled", "replaced /etc/sub/new.conf"} {
		if !strings.Contains(term.Screen.String(), text) {
			t.Errorf("the screen never said %q", text)
		}
	}
}

func TestInteractiveWithoutAutomergeShowsEverything(t *testing.T) {
	t.Parallel()

	tree := system(t)
	term := tuitest.New(rows, columns, "q")

	status, stdout, _ := interactive(t, tree, term, "--no-automerge")
	if status != cli.ExitFound || stdout != "" || !strings.Contains(term.Screen.String(), "4 updates") ||
		read(t, tree, "/etc/a.conf") != "a=1\n" {
		t.Errorf("run = %d, stdout %q", status, stdout)
	}
}

func TestInteractiveListsWhatAutomergeCouldNotMerge(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/env.d/dir/x", "x\n")

	live := filepath.Join(tree.Dir, "etc", "env.d", "99x")

	err := os.Remove(live)
	if err == nil {
		err = os.Symlink("dir", live)
	}

	if err != nil {
		t.Fatal(err)
	}

	term := tuitest.New(rows, columns, "q")

	status, _, stderr := interactive(t, tree, term)
	if status != cli.ExitIncomplete || !strings.Contains(stderr, etcupdate.ErrLinkNotFile.Error()) ||
		!strings.Contains(term.Screen.String(), maskedConf) {
		t.Errorf("run = %d, stderr %q; want the problem and the update on the list", status, stderr)
	}
}

func TestInteractiveNeedsATerminal(t *testing.T) {
	t.Parallel()

	tree := system(t)

	opts, err := parse([]string{rootFlag, tree.Dir})
	if err != nil {
		t.Fatal(err)
	}

	opts.console = tuitest.NoTerminal()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)
	if status != cli.ExitUsage || !strings.Contains(stderr.String(), "the full-screen list needs a terminal") ||
		!exists(tree, "/etc/._cfg0000_a.conf") {
		t.Errorf("run = %d, stderr %q; want a usage error before any merge", status, stderr.String())
	}
}

func TestDebianMergesTheUpdatesOfDpkg(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	for name, content := range map[string]string{
		"/etc/os-release": "ID=debian\n",
		aConf:             aLine, aConf + ".dpkg-dist": aComment,
		mConf: twenty(), mConf + ".ucf-dist": itsUpdate(),
		"/etc/n.conf.dpkg-new": newLine,
	} {
		vdbtest.File(t, dir, name, content)
	}

	unpacked := dpkgtest.New("nano", "7.2-2")
	unpacked.Status = "install ok unpacked"
	dpkgtest.Install(t, dir, unpacked)

	var stdout, stderr bytes.Buffer

	// What dpkg unpacked for a package that it has not configured is its own.
	status := Run(t.Context(), []string{rootFlag, dir, "-p"}, &stdout, &stderr)
	if status != cli.ExitOK ||
		stdout.String() != "merged /etc/a.conf without review: only comments and blank lines change\n" ||
		stderr.String() != "glus etc-update: 1 update needs a review: glus etc-update\n" {
		t.Errorf("--preen = %d\n%s\nstderr %q", status, stdout.String(), stderr.String())
	}

	root := vdbtest.Root(t, dir)

	content, err := root.ReadFile(aConf)
	if err != nil || string(content) != aComment {
		t.Errorf("%s = %q, %v", aConf, content, err)
	}
}
