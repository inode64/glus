package worldcmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/world"
)

const (
	rows        = 8
	columns     = 120
	lib         = "dev-libs/lib"
	uninstalled = "app-misc/uninstalled"
)

// redundant has top, which needs lib, both in world with an entry without an installed package.
func redundant(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed("app-misc/top-1", "0", map[string]string{"RDEPEND": lib})
	tree.Installed(lib+"-1", "0", nil)
	tree.Ebuild(portagetest.Main, "app-misc/top-1", map[string]string{"KEYWORDS": "amd64", "RDEPEND": lib})
	tree.Ebuild(portagetest.Main, lib+"-1", map[string]string{"KEYWORDS": "amd64"})
	tree.File(config.WorldFile, "app-misc/top\n"+lib+"\n"+uninstalled+"\n")

	return tree
}

// optionsOf are the options of glus world --redundant on tree, shown on console, on the running system when running
// is set, with an emerge --depclean that agrees.
func optionsOf(tree *portagetest.Tree, console *tuitest.Console, running bool) options {
	opts := options{
		console: nil, verify: func(context.Context, string) error { return nil }, dir: tree.Dir, elsewhere: "",
		keep: nil,
	}
	if !running {
		opts.elsewhere = tree.Dir
	}

	if console != nil {
		opts.console = console.Opener()
	}

	return opts
}

func interactive(t *testing.T, opts options) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), opts, false, true, false, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func worldFile(t *testing.T, tree *portagetest.Tree) string {
	t.Helper()

	data, err := tree.Root().ReadFile(config.WorldFile)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestListShowsWhoNeedsAnEntry(t *testing.T) {
	t.Parallel()

	tree := redundant(t)
	list := screenOf(t, tree)
	screen := list.View(rows, columns)

	header := "glus world  2 entries to review  2 to remove  root " + tree.Dir
	if !strings.Contains(screen[0], header) || !strings.Contains(screen[1], "remove  "+uninstalled+"  ") ||
		!strings.HasSuffix(screen[2], "remove  "+lib+"  redundant: needed by app-misc/top") {
		t.Fatalf("screen %q", screen)
	}

	for _, key := range []string{"j", tui.KeyEnter} {
		list.Handle(t.Context(), key, rows, func() {})
	}

	want := []string{
		tui.Bold + config.WorldFile + ":2: " + lib + tui.Plain, "redundant", "needed by:", "  app-misc/top",
	}
	if screen = list.View(rows, columns); !strings.HasSuffix(screen[0], "  2 of 2"+tui.Plain) ||
		strings.Join(screen[1:5], "\n") != strings.Join(want, "\n") {
		t.Fatalf("details %q", screen)
	}
}

// screenOf is the full-screen list of glus world --redundant on tree, the running system.
func screenOf(t *testing.T, tree *portagetest.Tree) *tui.Picker {
	t.Helper()

	opts := optionsOf(tree, nil, true)

	report, err := review(t.Context(), tree.Dir, world.Options{
		Keep: nil, Leave: nil, Verify: opts.verify, Backup: "", Fix: false, Redundant: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	return newScreen(report, opts)
}

func TestKeptEntriesStay(t *testing.T) {
	t.Parallel()

	tree := redundant(t)
	tree.File("/etc/portage/glus.yml", "world_keep:\n  - lib$\n")

	list := screenOf(t, tree)
	for _, key := range []string{"j", " "} {
		list.Handle(t.Context(), key, rows, func() {})
	}

	why := lib + ": kept: redundant, kept: --keep or world_keep lib$; needed by app-misc/top"
	if screen := list.View(rows, columns); !strings.Contains(screen[2], "kept    "+lib+"  ") || list.Status != why ||
		len(list.Chosen()) != 1 {
		t.Fatalf("screen %q, status %q", screen, list.Status)
	}
}

func TestRKeepsALineOfAnEntryTwiceInWorld(t *testing.T) {
	t.Parallel()

	tree := redundant(t)
	tree.File(config.WorldFile, "app-misc/top\n"+lib+"\n"+lib+"\n")

	// The second line is kept, and the first goes; the second is still told.
	status, stdout, _ := interactive(t, optionsOf(tree, tuitest.New(rows, columns, "G", "x", "r"), true))

	if status != cli.ExitFound || worldFile(t, tree) != "app-misc/top\n"+lib+"\n" ||
		!strings.Contains(stdout, config.WorldFile+":2: removed: "+lib) || strings.Contains(stdout, ":3: removed") {
		t.Fatalf("status %d, world %q, stdout %q", status, worldFile(t, tree), stdout)
	}
}

func TestRRemovesTheEntriesNotKept(t *testing.T) {
	t.Parallel()

	tree := redundant(t)

	// uninstalled is kept for this run, and lib goes.
	status, stdout, stderr := interactive(t, optionsOf(tree, tuitest.New(rows, columns, "x", "r"), true))

	if status != cli.ExitFound || worldFile(t, tree) != "app-misc/top\n"+uninstalled+"\n" ||
		!strings.Contains(stdout, ": removed: "+lib+": redundant: needed by app-misc/top\n") ||
		!strings.Contains(stdout, "Copy of world before the removal: ") ||
		stderr != "glus world: removing 1 entry, once emerge --pretend --depclean agrees\n" {
		t.Fatalf("status %d, world %q, stdout %q, stderr %q", status, worldFile(t, tree), stdout, stderr)
	}
}

func TestRRemovesNothingOfAnotherRoot(t *testing.T) {
	t.Parallel()

	tree := redundant(t)
	console := tuitest.New(rows, columns, "r", "q")

	status, stdout, stderr := interactive(t, optionsOf(tree, console, false))

	if status != cli.ExitFound || stdout != "" || stderr != "glus world: 2 entries to review\n" ||
		!strings.Contains(console.Screen.String(), "r acts on the running system alone, not on --root") ||
		worldFile(t, tree) != "app-misc/top\n"+lib+"\n"+uninstalled+"\n" {
		t.Fatalf("status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestInteractiveWithoutATerminalWritesTheFindings(t *testing.T) {
	t.Parallel()

	tree := redundant(t)
	opts := optionsOf(tree, nil, true)
	opts.console = tuitest.NoTerminal()

	status, stdout, _ := interactive(t, opts)
	if status != cli.ExitFound || !strings.Contains(stdout, lib+": redundant: needed by app-misc/top\n") {
		t.Fatalf("status %d, stdout %q", status, stdout)
	}

	// Without findings, no list either.
	tree.File(config.WorldFile, "app-misc/top\n")

	console := tuitest.New(rows, columns)

	status, stdout, _ = interactive(t, optionsOf(tree, console, true))
	if status != cli.ExitOK || stdout != "" || console.Started {
		t.Fatalf("status %d, stdout %q, started %t", status, stdout, console.Started)
	}
}
