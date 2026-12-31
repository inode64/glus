package securitycmd

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/glsa"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	rows     = 12
	columns  = 160
	upgraded = "--ask=n --oneshot --update --keep-going -- >=app-misc/foo-2:0"
)

// session is what a run on the full-screen list did: its exit status, what it wrote, what emerge got, empty when it
// did not run, and what the terminal showed.
type session struct {
	stdout, stderr, emerged, screen string
	status                          int
}

// interactive checks system as Run does on a terminal that keys are pressed on, with a fake emerge that answers
// status, on the running system unless elsewhere.
func interactive(t *testing.T, status string, elsewhere bool, keys ...string) session {
	t.Helper()

	return interactiveOn(t, system(t), status, elsewhere, keys...)
}

// interactiveOn checks tree as interactive does system.
func interactiveOn(t *testing.T, tree *portagetest.Tree, status string, elsewhere bool, keys ...string) session {
	t.Helper()

	dir := t.TempDir()
	called := filepath.Join(dir, "called")
	console := tuitest.New(rows, columns, keys...)

	opts := options{
		console: console.Opener(), root: tree.Dir,
		program: fakeprogram.Write(t, dir, "emerge", "echo \"$@\" >"+called+"\nexit "+status), elsewhere: "",
		asJSON: false, times: false,
	}
	if elsewhere {
		opts.elsewhere = tree.Dir
	}

	var stdout, stderr bytes.Buffer

	got := execute(t.Context(), opts, &stdout, &stderr)

	args, err := os.ReadFile(called) //nolint:gosec // The file of the fake emerge, in the test's directory.
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	return session{
		stdout: stdout.String(), stderr: stderr.String(), emerged: strings.TrimSpace(string(args)),
		screen: console.Screen.String(), status: got,
	}
}

func TestEUpgradesThePackagesWithAFix(t *testing.T) {
	t.Parallel()

	got := interactive(t, "0", false, "e")
	if got.status != cli.ExitOK || got.emerged != upgraded || got.stdout != "emerge "+upgraded+"\n" ||
		got.stderr != threeAffect {
		t.Fatalf("%+v", got)
	}

	for _, text := range []string{
		"glus security  3 of 5 advisories affect the system  1 package to upgrade  root ",
		"upgrade   202601-01  app-misc/foo-1  app-misc/foo: Multiple vulnerabilities; upgrade to app-misc/foo-2",
		"no fix    202601-02  app-misc/bar-1  app-misc/bar: Multiple vulnerabilities; no version is fixed",
	} {
		if !strings.Contains(got.screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}

	// The status of emerge is that of glus security.
	if got = interactive(t, "4", false, "e"); got.status != 4 {
		t.Fatalf("status %d, want the 4 of emerge", got.status)
	}
}

func TestDetailsTellTheAdvisory(t *testing.T) {
	t.Parallel()

	got := interactive(t, "0", false, "\r", "q", "j", " ", "q")
	if got.emerged != "" {
		t.Fatalf("q ran emerge %q", got.emerged)
	}

	for _, text := range []string{
		tui.Bold + "202601-01  app-misc/foo: Multiple vulnerabilities" + tui.Plain,
		"Package: app-misc/foo-1, slot 0, ::gentoo", tui.Yellow + "Fix: upgrade to app-misc/foo-2" + tui.Plain,
		"emerge --oneshot --update --keep-going '>=app-misc/foo-2:0'", "https://security.gentoo.org/glsa/202601-01",
		// A package without a fix stays.
		"app-misc/bar-1: no fix: no version is fixed",
	} {
		if !strings.Contains(got.screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestSpaceLeavesAPackageOutOfEachAdvisory(t *testing.T) {
	t.Parallel()

	// foo-1 is under a third advisory, fixed in 2.5.
	tree := system(t)
	tree.File(path.Join(portagetest.MainLocation, glsa.Dir, "glsa-202601-06.xml"), advisory("202601-06",
		"app-misc/foo", "*", `<unaffected range="ge">2.5</unaffected><vulnerable range="lt">2.5</vulnerable>`))

	got := interactiveOn(t, tree, "0", false, "e")
	if got.emerged != "--ask=n --oneshot --update --keep-going -- >=app-misc/foo-2:0 >=app-misc/foo-2.5:0" ||
		!strings.Contains(got.screen, "  1 package to upgrade  ") {
		t.Fatalf("%+v", got)
	}

	got = interactiveOn(t, tree, "0", false, " ", "e", "q")
	if got.emerged != "" || !strings.Contains(got.screen, "  0 packages to upgrade  ") ||
		!strings.Contains(got.screen, "nothing to upgrade: every package is left out or has no fix") {
		t.Fatalf("%+v", got)
	}
}

func TestLeavingEverythingOutUpgradesNothing(t *testing.T) {
	t.Parallel()

	got := interactive(t, "0", false, " ", "e", "q")
	if got.status != cli.ExitFound || got.emerged != "" || got.stdout != "" || got.stderr != threeAffect ||
		!strings.Contains(got.screen, "nothing to upgrade: every package is left out or has no fix") {
		t.Fatalf("%+v", got)
	}

	got = interactive(t, "0", true, "e", "q")
	if got.status != cli.ExitFound || got.emerged != "" ||
		!strings.Contains(got.screen, "e acts on the running system alone, not on --root ") {
		t.Fatalf("another root: %+v", got)
	}
}

func TestInteractiveWithoutATerminalWritesThePackages(t *testing.T) {
	t.Parallel()

	tree := system(t)
	opts := options{
		console: tuitest.NoTerminal(), root: tree.Dir, program: "", elsewhere: "", asJSON: false, times: false,
	}

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), opts, &stdout, &stderr)
	if status != cli.ExitFound || strings.Count(stdout.String(), "\n") != 3 {
		t.Fatalf("status %d, stdout %q", status, stdout.String())
	}

	if status, written, _ := run(t, rootFlag, tree.Dir, "--no-interactive"); status != cli.ExitFound ||
		written != stdout.String() {
		t.Fatalf("--no-interactive: %d, %q", status, written)
	}
}

func TestWrapSplitsBetweenWords(t *testing.T) {
	t.Parallel()

	got := strings.Join(wrap("one two three four", 9), "|")
	if got != "one two|three|four" {
		t.Fatalf("wrap = %q", got)
	}

	if utf8Got := strings.Join(wrap("áááá éééé", 9), "|"); utf8Got != "áááá éééé" {
		t.Fatalf("wrap UTF-8 = %q; want one line", utf8Got)
	}
}

func TestTTellsHowLongEachUpgradeTakesToBuild(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/var/log/emerge.log", "1700000000:  >>> emerge (1 of 1) app-misc/foo-1 to /\n"+
		"1700000090:  ::: completed emerge (1 of 1) app-misc/foo-1 to /\n")

	got := interactiveOn(t, tree, "0", false, "t", "q")
	for _, text := range []string{
		"  1 package to upgrade, about 1m30s  root ",
		"upgrade   1m30s  202601-01  app-misc/foo-1  app-misc/foo: Multiple vulnerabilities; upgrade to app-misc/foo-2",
		// What no version fixes is not built.
		"no fix           202601-02  app-misc/bar-1  app-misc/bar: Multiple vulnerabilities; no version is fixed",
	} {
		if !strings.Contains(got.screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}
