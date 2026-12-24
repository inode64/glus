package kernelcmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rows    = 14
	columns = 200
	removed = "6.6.1-gentoo"
	sources = "/usr/src/linux-6.6.1-gentoo"
)

// interactive runs glus kernel -i clean on the system at dir, on a terminal that keys are pressed on, and tells
// what the terminal showed.
func interactive(t *testing.T, dir string, keys ...string) (result, string) {
	t.Helper()

	opts, err := parse([]string{"-i", cleanAction})
	if err != nil {
		t.Fatal(err)
	}

	console := tuitest.New(rows, columns, keys...)
	opts.root, opts.mountInfo = dir, filepath.Join(dir, mountInfo)
	opts.console = console.Opener()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)

	return result{stdout: stdout.String(), stderr: stderr.String(), status: status}, console.Screen.String()
}

func exists(t *testing.T, dir, name string) bool {
	t.Helper()

	_, err := os.Lstat(filepath.Join(dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	return err == nil
}

func TestRRemovesTheKernelsNotKept(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)

	// 6.6.1-gentoo, the fourth, stays; the running kernel stays whatever the keys.
	got, screen := interactive(t, dir, "j", "j", " ", "j", " ", "r", "y")

	if got.status != cli.ExitOK || !strings.Contains(got.stdout, removed+": kept: chosen on the list\n") ||
		!strings.Contains(got.stdout, "Removed 5.15.0-gentoo:\n") || !exists(t, dir, "/boot/vmlinuz-"+removed) ||
		exists(t, dir, "/boot/config-5.15.0-gentoo") || exists(t, dir, modules+"5.10.0-gentoo") {
		t.Fatalf("%+v", got)
	}

	for _, text := range []string{
		"glus kernel clean  8 kernels  3 kernels to remove  running " + running + "  root " + dir,
		"kept    " + running + "  running", "remove  " + removed + "  29", "keep    " + removed + "  29",
		"left    6.1.0-gentoo-dist  left to sys-kernel/gentoo-kernel-bin-6.1.0, whose files its modules hold",
		running + ": kept: running", "Remove 2 kernels, 18? y/N",
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestAKeptKernelKeepsWhatItShares(t *testing.T) {
	t.Parallel()

	// 5.4.0-gentoo, the last, was built from the tree of 6.6.1-gentoo: kept, it keeps the tree.
	dir := newSystem(t)
	vdbtest.File(t, dir, modules+"5.4.0-gentoo/kernel/a.ko", "module")
	vdbtest.Link(t, dir, modules+"5.4.0-gentoo/build", sources)

	got, _ := interactive(t, dir, "G", " ", "r", "y")
	if got.status != cli.ExitOK || !exists(t, dir, sources) || exists(t, dir, "/boot/vmlinuz-"+removed) ||
		!strings.Contains(got.stdout, sources+" (5), which 5.4.0-gentoo uses as well: left\n") {
		t.Fatalf("%+v", got)
	}
}

func TestDetailsTellThePaths(t *testing.T) {
	t.Parallel()

	got, screen := interactive(t, newSystem(t), "\r", "q", "j", "j", "j", "\r", "q", "q")
	if got.status != cli.ExitOK || got.stdout != "Nothing removed\n" {
		t.Fatalf("%+v", got)
	}

	for _, text := range []string{
		tui.Bold + removed + ": clean removes it" + tui.Plain, tui.Red + "  /boot/vmlinuz-" + removed + " (6)" + tui.Plain,
		// The paths of a kept kernel are not left: it keeps them all.
		"  /usr/src/linux-6.12.5-gentoo (5), of sys-kernel/gentoo-sources-6.12.5\x1b[K",
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestDetailsCountTheKernelsKeptOnTheList(t *testing.T) {
	t.Parallel()

	// 5.4.0-gentoo, the last, was built from the tree of 6.6.1-gentoo, the fourth.
	dir := newSystem(t)
	vdbtest.File(t, dir, modules+"5.4.0-gentoo/kernel/a.ko", "module")
	vdbtest.Link(t, dir, modules+"5.4.0-gentoo/build", sources)

	_, screen := interactive(t, dir, "G", "\r", " ", "q", "g", "j", "j", "j", "\r", "q", "q")

	for _, text := range []string{
		tui.Bold + "5.4.0-gentoo: clean removes it" + tui.Plain,
		// Space on the paths draws them again.
		tui.Bold + "5.4.0-gentoo: kept: chosen on the list" + tui.Plain,
		"  " + sources + " (5), which 5.4.0-gentoo uses as well: left\x1b[K",
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestInteractiveWithoutATerminalRemovesNothing(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)

	opts, err := parse([]string{"-i", cleanAction})
	if err != nil {
		t.Fatal(err)
	}

	opts.root, opts.mountInfo = dir, filepath.Join(dir, mountInfo)

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)
	if status != cli.ExitOK || !strings.Contains(stdout.String(), "Would remove 3 kernels, 47\n") ||
		stderr.String() != "glus kernel: -i needs a terminal: nothing is removed\n" ||
		!exists(t, dir, "/boot/vmlinuz-"+removed) {
		t.Fatalf("status %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}

	for _, args := range [][]string{{"-i", listAction}, {"-i", "-p", cleanAction}} {
		_, err = parse(args)
		if !errors.Is(err, errInteractive) {
			t.Errorf("parse(%q) = %v", args, err)
		}
	}
}
