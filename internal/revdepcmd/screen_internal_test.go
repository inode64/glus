package revdepcmd

import (
	"debug/elf"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/revdep/revdeptest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rows    = 10
	columns = 120
	stray   = "/usr/bin/stray"
	// other is a package with a broken program, which no repository has any more.
	other   = "app-misc/other-1"
	rebuilt = "--ask=n --keep-going -v --oneshot --complete-graph=y -- app-misc/broken:0"
)

// interactive is the fixture with a broken program of broken, another of other, and one of no package, shown on a
// terminal that keys are pressed on.
func interactive(t *testing.T, keys ...string) (*fixture, *tuitest.Console) {
	t.Helper()

	fix := newFixture(t, "0")
	fix.breakProgram(t, stable())
	revdeptest.Object(t, fix.tree.Dir, "/usr/bin/other", elf.ELFCLASS64, "", gone)
	vdbtest.Install(t, fix.tree.Dir, other, "0", "dir /usr/bin", "obj /usr/bin/other 0 1")
	revdeptest.Object(t, fix.tree.Dir, stray, elf.ELFCLASS64, "", gone)

	fix.opts.interactive = true
	console := tuitest.New(rows, columns, keys...)
	fix.opts.console = console.Opener()

	return fix, console
}

func TestInteractiveRebuildsThePackagesNotLeftOut(t *testing.T) {
	t.Parallel()

	fix, console := interactive(t, "e")

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || fix.emerged(t) != rebuilt || !strings.HasSuffix(stdout, "\nemerge "+rebuilt+"\n") ||
		!strings.Contains(stdout, stray+" (no package) needs "+gone+"\n") ||
		stderr != "glus revdep: Not rebuilt: app-misc/other:0, which no repository has any more\n" {
		t.Fatalf("status %d, emerge %q, stdout %q, stderr %q", status, fix.emerged(t), stdout, stderr)
	}

	screen := console.Screen.String()
	for _, text := range []string{
		"glus revdep  3 broken files  1 package to rebuild  root " + fix.tree.Dir,
		"rebuild   app-misc/broken:0  1 broken file", "left      app-misc/other:0  1 broken file",
		"left      " + stray + "  needs " + gone,
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestInteractiveLeavingEverythingOutBuildsNothing(t *testing.T) {
	t.Parallel()

	// The terminal reads Enter as a carriage return.
	fix, console := interactive(t, "\r", " ", "e", "q", "q")

	status, stdout, _ := fix.run(t)
	if status != cli.ExitFound || fix.emerged(t) != "" || strings.Contains(stdout, "emerge ") {
		t.Fatalf("status %d, emerge %q, stdout %q", status, fix.emerged(t), stdout)
	}

	screen := console.Screen.String()
	for _, text := range []string{
		tui.Bold + broken + tui.Plain, "  needs " + gone, "nothing to rebuild: every package is left out",
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestInteractiveRebuildsNoOtherRoot(t *testing.T) {
	t.Parallel()

	fix, console := interactive(t, "e", "q")
	fix.opts.elsewhere = fix.tree.Dir

	if status, _, _ := fix.run(t); status != cli.ExitFound || fix.emerged(t) != "" ||
		!strings.Contains(console.Screen.String(), "e acts on the running system alone, not on --root") {
		t.Fatalf("status %d, emerge %q", status, fix.emerged(t))
	}
}

func TestInteractiveWithoutATerminalBuildsNothing(t *testing.T) {
	t.Parallel()

	fix, _ := interactive(t)
	fix.opts.console = nil

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitFound || fix.emerged(t) != "" ||
		stderr != "glus revdep: -i needs a terminal: nothing is built\n" ||
		!strings.HasPrefix(stdout, broken+" ("+brokenP+") needs "+gone+"\n") {
		t.Fatalf("status %d, emerge %q, stdout %q, stderr %q", status, fix.emerged(t), stdout, stderr)
	}
}

func TestTTellsHowLongEachPackageTakesToBuild(t *testing.T) {
	t.Parallel()

	fix, console := interactive(t, "t", "q")
	fix.tree.File("/var/log/emerge.log", "1700000000:  >>> emerge (1 of 1) "+brokenP+" to /\n"+
		"1700000090:  ::: completed emerge (1 of 1) "+brokenP+" to /\n")
	fix.run(t)

	screen := console.Screen.String()
	for _, text := range []string{
		"  1 package to rebuild, about 1m30s  root ",
		"rebuild   1m30s  app-misc/broken:0  1 broken file",
		// emerge builds neither what no repository has nor a file of no package.
		"left             app-misc/other:0  1 broken file", "left             " + stray + "  needs " + gone,
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}
