package ecleancmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/eclean"
)

const (
	rows      = 8
	columns   = 160
	distfiles = "distfiles"
	zap       = "zap-1.tar.gz"
	abc       = "abc.tar.gz"
)

// interactive runs glus eclean -i with args on console, or without a terminal when console is nil.
func (f *fixture) interactive(t *testing.T, console *tuitest.Console, args ...string) result {
	t.Helper()

	return f.whileListed(t, console, func() {}, args...)
}

// whileListed is interactive with change run once glus eclean read the system, and before the first key.
func (f *fixture) whileListed(t *testing.T, console *tuitest.Console, change func(), args ...string) result {
	t.Helper()

	opts, err := parse(append([]string{"-i"}, args...))
	if err != nil {
		t.Fatal(err)
	}

	opts.root, opts.reindex = f.opts.root, f.opts.reindex
	if console != nil {
		opts.console = func() (tui.Console, error) {
			change()

			return console, nil
		}
	}

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)

	return result{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

// withDistfiles is the fixture with two more distfiles that nothing fetches: zap, the largest, and abc, the
// smallest, so that the order by size is zap, foo-2, abc, and that by name the other way.
func withDistfiles(t *testing.T) *fixture {
	t.Helper()

	fix := newFixture(t, "0")
	fix.tree.File(path.Join(distdir, zap), "123")
	fix.tree.File(path.Join(distdir, abc), "1")

	return fix
}

func (f *fixture) read(t *testing.T, name string) string {
	t.Helper()

	data, err := f.tree.Root().ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestListRemovesTheFilesNotKept(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)
	console := tuitest.New(rows, columns, "j", " ", "r", "y")

	got := fix.interactive(t, console, distfiles)

	want := distdir + "/" + abc + " (1)\n" + distdir + "/" + zap + " (3)\nRemoved 2 files, 4\n"
	if got.status != cli.ExitOK || got.stdout != want || got.stderr != "" ||
		!fix.exists(path.Join(distdir, "foo-2.tar.gz")) {
		t.Fatalf("glus eclean -i distfiles = %+v", got)
	}

	screen := console.Screen.String()
	for _, text := range []string{
		"glus eclean distfiles  3 files, 6  3 to remove, 6  sorted by size  root " + fix.tree.Dir,
		"remove          3  " + zap, "keep            2  foo-2.tar.gz", "Remove 2 files, 4? y/N",
	} {
		if !strings.Contains(screen, text) {
			t.Errorf("the screen lacks %q", text)
		}
	}
}

func TestHeaderNamesTheRunningSystem(t *testing.T) {
	t.Parallel()

	// glus eclean has no --root: it cleans the running system, which the header names as /.
	opts, err := parse([]string{"-i", distfiles})
	if err != nil {
		t.Fatal(err)
	}

	root, err := fsroot.New(opts.root)
	if err != nil {
		t.Fatal(err)
	}

	list := newScreen(opts, root, []eclean.File{{Base: distdir, Name: zap, Package: "", Size: 1, Directory: false}})
	if header := list.Header(); !strings.HasSuffix(header, "  root /") {
		t.Fatalf("header %q", header)
	}
}

func TestWhatIsNeededSinceTheListShowedStays(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ what, dir, needed, other string }{
		{what: distfiles, dir: distdir, needed: "foo-2.tar.gz", other: abc},
		{what: packagesArg, dir: pkgdir, needed: "app-misc/foo-2.tbz2", other: "app-misc/bar-1.tbz2"},
	} {
		fix := newFixture(t, "0")
		fix.tree.File(path.Join(test.dir, test.other), "1")

		got := fix.whileListed(t, tuitest.New(rows, columns, "r", "y"), func() {
			fix.tree.Installed("app-misc/foo-2", "0", nil)
		}, test.what)

		needed := path.Join(test.dir, test.needed)
		if got.status != cli.ExitOK || !fix.exists(needed) || fix.exists(path.Join(test.dir, test.other)) ||
			!strings.HasPrefix(got.stdout, needed+": left: changed since the list showed it\n") ||
			!strings.HasSuffix(got.stdout, "\nRemoved 1 file, 1\n") {
			t.Errorf("glus eclean -i %s = %+v", test.what, got)
		}
	}
}

func TestRAsksBeforeItRemoves(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)

	got := fix.interactive(t, tuitest.New(rows, columns, "r", "n", "q"), distfiles)
	if got.status != cli.ExitOK || got.stdout != "Nothing removed\n" || !fix.exists(path.Join(distdir, abc)) {
		t.Fatalf("glus eclean -i distfiles, r n q = %+v", got)
	}
}

func TestSSortsByName(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)
	opts := *fix.opts
	opts.what = distfiles

	system, err := eclean.Open(t.Context(), fix.tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	files, err := system.Distfiles(t.Context(), eclean.ParseExclusions(""))
	if err != nil {
		t.Fatal(err)
	}

	list := newScreen(&opts, fix.tree.Root(), files)
	list.Handle(t.Context(), "s", rows, func() {})

	// The cursor stays on zap, the first by size and the last by name.
	screen := list.View(rows, columns)
	if !strings.Contains(screen[0], "sorted by name") || !strings.HasSuffix(screen[1], "  "+abc) ||
		!strings.Contains(screen[3], zap) || list.files[list.Cursor()].Name != zap {
		t.Fatalf("screen %q", screen)
	}
}

func TestAKeepsAFileForGood(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)
	console := tuitest.New(rows, columns, "a", " ", "q")

	got := fix.interactive(t, console, distfiles)

	exclusions := "/etc/eclean/distfiles.exclude"
	if got.status != cli.ExitOK || got.stdout != "Nothing removed\n" ||
		got.stderr != "glus eclean: added zap-1\\.tar\\.gz$ to "+exclusions+"\n" ||
		fix.read(t, exclusions) != "zap-1\\.tar\\.gz$\n" ||
		!strings.Contains(console.Screen.String(), zap+": excluded: kept by zap-1\\.tar\\.gz$ of "+exclusions) {
		t.Fatalf("glus eclean -i distfiles, a = %+v", got)
	}

	if got = fix.run(t, "-p", distfiles); strings.Contains(got.stdout, zap) {
		t.Fatalf("the exclusion did not keep zap: %+v", got)
	}

	// A binary package is kept by its package, after the lines already there.
	fix.tree.File("/etc/eclean/packages.exclude", "# kept\ndev-libs/kept")

	if got = fix.interactive(t, tuitest.New(rows, columns, "a", "q"), packagesArg); got.status != cli.ExitOK ||
		fix.read(t, "/etc/eclean/packages.exclude") != "# kept\ndev-libs/kept\napp-misc/foo\n" {
		t.Fatalf("glus eclean -i packages, a = %+v", got)
	}
}

func TestAWritesTheFileThatTheLinkOfELeadsTo(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)
	dir := t.TempDir()
	shared, link := filepath.Join(dir, "shared.exclude"), filepath.Join(dir, "link.exclude")

	err := os.WriteFile(shared, []byte("# shared\n"), 0o600)
	if err == nil {
		err = os.Symlink("shared.exclude", link)
	}

	if err != nil {
		t.Fatal(err)
	}

	got := fix.interactive(t, tuitest.New(rows, columns, "a", "q"), "-e", link, distfiles)

	data, err := os.ReadFile(shared) //nolint:gosec // The exclusion file of the test, in its directory.
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}

	if got.status != cli.ExitOK || string(data) != "# shared\nzap-1\\.tar\\.gz$\n" || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("glus eclean -i -e LINK distfiles, a = %+v, shared %q, link mode %v", got, data, info.Mode())
	}
}

func TestListQuotesWhatTheTerminalWouldRun(t *testing.T) {
	t.Parallel()

	// The escape would set the title of the terminal.
	const title = "\x1b]0;title\a"

	fix := withDistfiles(t)
	fix.tree.File(path.Join(distdir, title+"-1.tar.gz"), "1234")

	console := tuitest.New(rows, columns, " ", " ", "a", "q")

	got := fix.interactive(t, console, distfiles)
	if screen := console.Screen.String(); strings.Contains(screen, title) ||
		!strings.Contains(screen, `4  $'\x1b]0;title\x07-1.tar.gz'`) ||
		!strings.Contains(screen, `$'\x1b]0;title\x07-1.tar.gz' kept for this run`) {
		t.Errorf("screen %q", screen)
	}

	if strings.Contains(got.stderr, title) || !strings.HasPrefix(got.stderr, "glus eclean: added $'\\x1b") {
		t.Errorf("stderr %q", got.stderr)
	}
}

func TestADoesNotKeepADistfileThatNoLineKeeps(t *testing.T) {
	t.Parallel()

	// A line that starts with # is a comment, and the spaces around one are not of the name.
	for _, name := range []string{"#" + zap + "#", " " + zap} {
		fix := withDistfiles(t)
		fix.tree.File(path.Join(distdir, name), "1234")

		console := tuitest.New(rows, columns, "a", "q")

		got := fix.interactive(t, console, distfiles)
		if got.status != cli.ExitOK || got.stderr != "" || fix.exists("/etc/eclean/distfiles.exclude") ||
			!strings.Contains(console.Screen.String(),
				"not kept: /etc/eclean/distfiles.exclude: "+name+": "+errUnnamed.Error()) {
			t.Errorf("glus eclean -i distfiles, a on %q = %+v", name, got)
		}
	}
}

func TestADoesNotKeepAPackageThatALineWithBangCleans(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)
	exclusions := "/etc/eclean/packages.exclude"
	fix.tree.File(exclusions, "!app-misc/foo\n")

	console := tuitest.New(rows, columns, "a", "q")

	got := fix.interactive(t, console, packagesArg)
	if got.status != cli.ExitOK || fix.read(t, exclusions) != "!app-misc/foo\n" || got.stderr != "" ||
		!strings.Contains(console.Screen.String(), "not kept: "+exclusions+": !app-misc/foo: "+errCleaned.Error()) {
		t.Fatalf("glus eclean -i packages, a = %+v", got)
	}
}

func TestInteractiveWithoutATerminalRemovesNothing(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)

	got := fix.interactive(t, nil, distfiles)
	if got.status != cli.ExitOK || !strings.HasSuffix(got.stdout, "Would remove 3 files, 6\n") ||
		got.stderr != "glus eclean: -i needs a terminal: nothing is removed\n" || !fix.exists(path.Join(distdir, zap)) {
		t.Fatalf("glus eclean -i distfiles without a terminal = %+v", got)
	}

	_, err := parse([]string{"-i", "-p", distfiles})
	if !errors.Is(err, errInteractive) {
		t.Fatalf("-i -p: %v", err)
	}
}
