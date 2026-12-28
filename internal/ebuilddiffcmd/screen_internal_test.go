package ebuilddiffcmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	rows    = 16
	columns = 160
	baz     = "app-misc/baz-3"
)

// changed is the system of the other tests with baz too, whose ebuild lost its src_install.
func changed(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := system(t)
	tree.Ebuild(portagetest.Main, baz, nil)
	tree.Installed(baz, "0", map[string]string{"baz-3.ebuild": eapi + "\nsrc_install() {\n\tdefault\n}"})

	return tree
}

// screenOf is the full-screen list of what changed in tree.
func screenOf(t *testing.T, tree *portagetest.Tree) (*tui.Picker, []change) {
	t.Helper()

	out, status := compare(t.Context(), optionsOf(tree, nil), io.Discard)
	if status != cli.ExitFound {
		t.Fatalf("compare = %d, %+v", status, out)
	}

	return newScreen(optionsOf(tree, nil), out), out.Changes
}

// optionsOf are the options of a comparison of tree on console, or without one when it is nil.
func optionsOf(tree *portagetest.Tree, console *tuitest.Console) options {
	opts := options{
		console: nil, program: "", elsewhere: "", root: tree.Dir, deps: nil, names: nil, asJSON: false, list: false,
		times: false, noInteractive: false,
	}

	if console != nil {
		opts.console = console.Opener()
	}

	return opts
}

func press(t *testing.T, list *tui.Picker, keys ...string) {
	t.Helper()

	for _, key := range keys {
		if list.Handle(t.Context(), key, rows, func() {}) {
			t.Fatalf("%q closed the list", key)
		}
	}
}

// plain is a line of the screen without its escape sequences.
func plain(line string) string {
	for _, sequence := range []string{tui.Reverse, tui.Bold, tui.Red, tui.Green, tui.Yellow, tui.Cyan, tui.Plain} {
		line = strings.ReplaceAll(line, sequence, "")
	}

	return strings.TrimRight(line, " ")
}

func TestListLeavesPackagesOutOfTheRebuild(t *testing.T) {
	t.Parallel()

	tree := changed(t)
	list, changes := screenOf(t, tree)
	screen := list.View(rows, columns)

	header := "glus ebuild-diff  2 of 3 ebuilds changed  2 to rebuild  root " + tree.Dir +
		"  2 packages without an ebuild"
	if len(screen) != rows || plain(screen[0]) != header {
		t.Fatalf("screen %q", screen)
	}

	bazLine := "rebuild   app-misc/baz-3::gentoo  3 lines removed"
	fooLine := "rebuild   app-misc/foo-1::gentoo  1 line added; keyword ~amd64 -> amd64"

	if plain(screen[1]) != bazLine || plain(screen[2]) != fooLine || !strings.HasPrefix(screen[1], tui.Reverse) ||
		strings.HasPrefix(screen[2], tui.Reverse) {
		t.Fatalf("rows %q, %q", screen[1], screen[2])
	}

	press(t, list, "j", " ")
	screen = list.View(rows, columns)

	if !strings.Contains(plain(screen[0]), "  1 to rebuild  ") ||
		plain(screen[2]) != "excluded  app-misc/foo-1::gentoo  1 line added; keyword ~amd64 -> amd64" ||
		plain(screen[rows-2]) != foo+" left out of the rebuild" {
		t.Fatalf("after Space: %q", screen)
	}

	if rebuild := list.Pick(changes); len(rebuild) != 1 || rebuild[0].Package != baz {
		t.Fatalf("rebuild = %+v", rebuild)
	}

	press(t, list, "x")

	if len(list.Pick(changes)) != 2 || plain(list.View(rows, columns)[rows-2]) != foo+" back in the rebuild" {
		t.Fatal("x did not take foo back in the rebuild")
	}
}

func TestChangesShowInTheColoursOfDiff(t *testing.T) {
	t.Parallel()

	list, _ := screenOf(t, changed(t))

	press(t, list, "j", tui.KeyEnter)
	screen := list.View(rows, columns)

	want := []string{
		tui.Reverse + "rebuild  app-misc/foo-1::gentoo  1 line added; keyword ~amd64 -> amd64  2 of 2" + tui.Plain,
		tui.Yellow + "keyword ~amd64 -> amd64" + tui.Plain,
		tui.Bold + "--- /var/db/pkg/app-misc/foo-1/foo-1.ebuild" + tui.Plain,
		tui.Bold + "+++ /var/db/repos/gentoo/app-misc/foo/foo-1.ebuild" + tui.Plain,
		tui.Cyan + "@@ -2 +2 @@" + tui.Plain,
		" EAPI=8",
		" inherit autotools",
		tui.Green + "+PATCHES=( \"${FILESDIR}\"/fix.patch )" + tui.Plain,
		" src_install() {",
		// The tab of the ebuild shows as the spaces up to its stop.
		"         default",
		" }",
	}

	for index, line := range want {
		if screen[index] != line {
			t.Errorf("line %d = %q; want %q", index, screen[index], line)
		}
	}

	press(t, list, "p")
	screen = list.View(rows, columns)

	if !strings.HasSuffix(plain(screen[0]), "  1 of 2") || screen[5] != tui.Red+"-src_install() {"+tui.Plain {
		t.Fatalf("p did not show baz: %q", screen)
	}

	// No package before the first: p stays on it, and q goes back to the list with the cursor on it.
	press(t, list, "p", "q")

	if screen = list.View(rows, columns); !strings.HasPrefix(plain(screen[0]), "glus ebuild-diff ") ||
		!strings.HasPrefix(screen[1], tui.Reverse) {
		t.Fatalf("q did not go back to the list with the cursor on baz: %q", screen)
	}

	if !list.Handle(t.Context(), "q", rows, func() {}) {
		t.Fatal("q did not close the list")
	}
}

func TestChangesScroll(t *testing.T) {
	t.Parallel()

	list, _ := screenOf(t, changed(t))
	// The two lines of the body show the keyword and the name of the installed ebuild of foo, out of its 11 lines.
	const small = 5

	for _, key := range []string{"j", tui.KeyEnter, tui.KeyDown} {
		if list.Handle(t.Context(), key, small, func() {}) {
			t.Fatalf("%q closed the list", key)
		}
	}

	if screen := list.View(small, columns); plain(screen[1]) != "--- /var/db/pkg/app-misc/foo-1/foo-1.ebuild" {
		t.Fatalf("after ↓: %q", screen)
	}

	list.Handle(t.Context(), tui.KeyEnd, small, func() {})

	if screen := list.View(small, columns); plain(screen[1]) != "         default" || plain(screen[2]) != " }" {
		t.Fatalf("after End: %q", screen)
	}
}

// interactive compares tree as Run does on a terminal, on term.
func interactive(t *testing.T, tree *portagetest.Tree, term *tuitest.Console) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), optionsOf(tree, term), &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestInteractiveRebuildsThePackagesNotLeftOut(t *testing.T) {
	t.Parallel()

	// Show the changes of baz, go on to foo, leave it out, go back and quit.
	term := tuitest.New(rows, columns, "\r", "n", "x", "q", "q")

	status, stdout, stderr := interactive(t, changed(t), term)

	notes := "glus ebuild-diff: 2 of 3 ebuilds changed in the repositories since the merge; 2 packages without an " +
		"ebuild of the installed version; 1 left out of the rebuild\n" +
		"glus ebuild-diff: to rebuild the others: emerge " + rebuildOptions + " =app-misc/baz-3::gentoo\n"
	if status != cli.ExitFound || !term.Started || !term.Closed || stdout != "" || stderr != notes {
		t.Fatalf("run = %d, started %t, closed %t, stdout %q, stderr %q", status, term.Started, term.Closed, stdout,
			stderr)
	}

	if !strings.Contains(term.Screen.String(), tui.Green+"+PATCHES=") {
		t.Error("the changes of foo never showed")
	}
}

func TestInteractiveLeavingEverythingOutRebuildsNothing(t *testing.T) {
	t.Parallel()

	term := tuitest.New(rows, columns, " ", "j", " ", "q")

	status, _, stderr := interactive(t, changed(t), term)
	if status != cli.ExitFound || strings.Contains(stderr, "emerge") || !strings.Contains(stderr, "; 2 left out") {
		t.Fatalf("run = %d, stderr %q", status, stderr)
	}
}

func TestInteractiveWithoutChangesTakesNoTerminal(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/bar-2", nil)
	tree.Installed("app-misc/bar-2", "0", map[string]string{"bar-2.ebuild": "# another comment\n" + eapi})

	term := tuitest.New(rows, columns, "q")

	status, stdout, stderr := interactive(t, tree, term)
	if status != cli.ExitOK || term.Started || stdout != "" ||
		stderr != "glus ebuild-diff: 0 of 1 ebuild changed in the repositories since the merge\n" {
		t.Fatalf("run = %d, started %t, stdout %q, stderr %q", status, term.Started, stdout, stderr)
	}
}

func TestInteractiveWithoutATerminalWritesTheChanges(t *testing.T) {
	t.Parallel()

	tree := system(t)
	opts := optionsOf(tree, nil)
	opts.console = tuitest.NoTerminal()

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), opts, &stdout, &stderr)

	written, _, notes := run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || written != cli.ExitFound || stdout.String() == "" ||
		!strings.HasPrefix(stdout.String(), "app-misc/foo-1::gentoo: ") || stderr.String() != notes {
		t.Fatalf("run = %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}
}

func TestERebuildsAtOnce(t *testing.T) {
	t.Parallel()

	// e closes the list from the changes too.
	list, _ := screenOf(t, changed(t))
	press(t, list, tui.KeyEnter)

	if !list.Handle(t.Context(), "e", rows, func() {}) || !list.Acted {
		t.Fatal("e did not close the list to rebuild")
	}

	list, _ = screenOf(t, changed(t))
	press(t, list, " ", "j", " ", "e")

	if list.Acted || list.Status != "nothing to rebuild: every package is left out" {
		t.Fatalf("e with every package left out: emerge %t, status %q", list.Acted, list.Status)
	}
}

// rebuilt compares tree as Run does on a terminal, on term, with a fake emerge that answers status. It returns the
// exit status, what was written and what emerge got, empty when it did not run.
func rebuilt(t *testing.T, tree *portagetest.Tree, term *tuitest.Console, status string) (int, string, string, string) {
	t.Helper()

	dir := t.TempDir()
	called := filepath.Join(dir, "called")
	opts := optionsOf(tree, term)
	opts.program = fakeprogram.Write(t, dir, "emerge", "echo \"$@\" >"+called+"\nexit "+status)

	var stdout, stderr bytes.Buffer

	code := execute(t.Context(), opts, &stdout, &stderr)

	emerged, err := os.ReadFile(called) //nolint:gosec // The file of the fake, in a directory of the test.
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	return code, stdout.String(), stderr.String(), strings.TrimSuffix(string(emerged), "\n")
}

func TestInteractiveRebuildsWithEmerge(t *testing.T) {
	t.Parallel()

	// Leave baz out, then rebuild foo.
	term := tuitest.New(rows, columns, " ", "e")

	status, stdout, stderr, emerged := rebuilt(t, changed(t), term, "0")

	// The binary package of the version comes from the ebuild before the change.
	want := "--ask=n --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going -- =app-misc/foo-1::gentoo"
	tally := "glus ebuild-diff: 2 of 3 ebuilds changed in the repositories since the merge; 2 packages without an " +
		"ebuild of the installed version; 1 left out of the rebuild\n"

	if status != cli.ExitOK || !term.Closed || emerged != want || stdout != "emerge "+want+"\n" || stderr != tally {
		t.Fatalf("run = %d, closed %t, emerge %q, stdout %q, stderr %q", status, term.Closed, emerged, stdout, stderr)
	}

	status, _, _, emerged = rebuilt(t, changed(t), tuitest.New(rows, columns, "e"), "4")
	if status != 4 || !strings.HasSuffix(emerged, " -- =app-misc/baz-3::gentoo =app-misc/foo-1::gentoo") {
		t.Fatalf("run = %d, want the 4 of emerge; emerge %q", status, emerged)
	}
}

func TestInteractiveRebuildsNoOtherRoot(t *testing.T) {
	t.Parallel()

	tree := changed(t)
	term := tuitest.New(rows, columns, "e", "q")

	// With --root of another system, as Run tells it.
	opts := optionsOf(tree, term)
	opts.elsewhere = tree.Dir

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), opts, &stdout, &stderr)
	if status != cli.ExitFound ||
		!strings.Contains(stderr.String(), "to rebuild them: emerge "+rebuildOptions) ||
		!strings.Contains(term.Screen.String(), "e acts on the running system alone, not on --root "+tree.Dir) {
		t.Fatalf("run = %d, stderr %q", status, stderr.String())
	}
}

func TestTTellsHowLongEachPackageTakesToBuild(t *testing.T) {
	t.Parallel()

	tree := changed(t)
	tree.File("/var/log/emerge.log", fooBuilt)

	list, _ := screenOf(t, tree)
	press(t, list, "t")
	screen := list.View(rows, columns)

	if !strings.Contains(plain(screen[0]), "  2 to rebuild, at least 1m30s  root ") ||
		plain(screen[1]) != "rebuild   unknown  app-misc/baz-3::gentoo  3 lines removed" ||
		plain(screen[2]) != "rebuild     1m30s  app-misc/foo-1::gentoo  1 line added; keyword ~amd64 -> amd64" {
		t.Fatalf("screen %q", screen)
	}
}

func TestTheListOpensWithTheBuildTimes(t *testing.T) {
	t.Parallel()

	tree := changed(t)
	tree.File("/var/log/emerge.log", fooBuilt)

	term := tuitest.New(rows, columns, "q")
	opts := optionsOf(tree, term)
	opts.times = true

	status := execute(t.Context(), opts, io.Discard, io.Discard)
	if status != cli.ExitFound || !strings.Contains(term.Screen.String(), "  2 to rebuild, at least 1m30s  root ") {
		t.Fatalf("run = %d, screen %q", status, term.Screen.String())
	}
}
