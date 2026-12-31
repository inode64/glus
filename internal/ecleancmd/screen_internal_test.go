package ecleancmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/eclean"
	"github.com/inode64/glus/portage/vdb/vdbtest"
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

func TestAKeepsOneDistfileWithLineBreaks(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ name, line string }{
		{"a\nzap", `a\nzap$`},
		{"a\rzap", `a\rzap$`},
		{"a\r\nzap", `a\r\nzap$`},
		{`a\nzap`, `a\\nzap$`},
	} {
		fix := withDistfiles(t)
		want := fix.run(t, "-p", distfiles)
		fix.tree.File(path.Join(distdir, test.name), "1234")

		got := fix.interactive(t, tuitest.New(rows, columns, "a", "q"), distfiles)
		line := fix.read(t, "/etc/eclean/distfiles.exclude")

		after := fix.run(t, "-p", distfiles)
		if got.status != cli.ExitOK || line != test.line+"\n" || after != want {
			t.Errorf("a on %q wrote %q, next preview = %+v, want %+v", test.name, line, after, want)
		}
	}
}

func TestBrokenExclusionLinksStopRemoval(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ what, file string }{
		{distfiles, path.Join(distdir, "foo-2.tar.gz")},
		{packagesArg, path.Join(pkgdir, "app-misc/foo-2.tbz2")},
	} {
		for _, link := range []string{eclean.ConfDir, path.Join(eclean.ConfDir, test.what+".exclude")} {
			fix := newFixture(t, "0")
			vdbtest.Link(t, fix.tree.Dir, link, "missing")

			got := fix.run(t, test.what)
			if got.status != cli.ExitIncomplete || got.stdout != "" || !strings.Contains(got.stderr, link) ||
				!fix.exists(test.file) || fix.emaint(t) != "" {
				t.Errorf("glus eclean %s with broken %s = %+v, kept = %t", test.what, link, got, fix.exists(test.file))
			}
		}
	}
}

func TestADoesNotReplaceABrokenExclusionLink(t *testing.T) {
	t.Parallel()

	const link = "/etc/eclean/distfiles.exclude"

	for _, args := range [][]string{{distfiles}, {"-e", "", distfiles}} {
		fix := withDistfiles(t)
		fix.tree.File("/etc/eclean/shared", "# shared\n")
		vdbtest.Link(t, fix.tree.Dir, link, "shared")

		if args[0] == "-e" {
			args[1] = filepath.Join(fix.tree.Dir, link)
		}

		console := tuitest.New(rows, columns, "a", "r", "y")
		got := fix.whileListed(t, console, func() {
			err := os.Remove(fix.tree.Root().Host("/etc/eclean/shared"))
			if err != nil {
				t.Fatal(err)
			}
		}, args...)

		target, err := fix.tree.Root().Readlink(link)
		if err != nil || target != "shared" || got.status != cli.ExitIncomplete || got.stdout != "" ||
			!strings.Contains(console.Screen.String(), "not kept:") || !fix.exists(path.Join(distdir, abc)) {
			t.Errorf("glus eclean -i %v = %+v, link target %q, error %v", args, got, target, err)
		}
	}
}

func TestACreatesTheFileInALinkedExclusionDirectory(t *testing.T) {
	t.Parallel()

	fix := withDistfiles(t)
	vdbtest.Dir(t, fix.tree.Dir, "/shared")
	vdbtest.Link(t, fix.tree.Dir, eclean.ConfDir, "/shared")

	got := fix.interactive(t, tuitest.New(rows, columns, "a", "q"), distfiles)

	target, err := fix.tree.Root().Readlink(eclean.ConfDir)
	if err != nil || target != "/shared" || got.status != cli.ExitOK ||
		fix.read(t, "/shared/distfiles.exclude") != "zap-1\\.tar\\.gz$\n" {
		t.Errorf("glus eclean -i distfiles = %+v, directory link %q, error %v", got, target, err)
	}
}

func TestARefusesASpecialExclusionTarget(t *testing.T) {
	t.Parallel()

	const link = "/etc/eclean/distfiles.exclude"

	fix := withDistfiles(t)
	root := fix.tree.Root()
	vdbtest.Link(t, fix.tree.Dir, link, "pipe")

	err := syscall.Mkfifo(root.Host("/etc/eclean/pipe"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	// Opening the pipe to read it would wait for a writer.
	fix.opts.what = distfiles

	list := newScreen(fix.opts, root, nil)
	for _, exclude := range []string{"", root.Host(link)} {
		fix.opts.exclude = exclude

		name, host, resolveErr := list.exclusionFile()
		if resolveErr == nil || host != "" || !strings.Contains(resolveErr.Error(), name) {
			t.Errorf("a with %q would write to %q, error %v", name, host, resolveErr)
		}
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

	// Lines lose their leading spaces, skip comments and must be valid UTF-8 patterns.
	for _, name := range []string{"#" + zap + "#", " " + zap, "bad\xff.zip"} {
		fix := withDistfiles(t)
		fix.tree.File(path.Join(distdir, name), "1234")

		console := tuitest.New(rows, columns, "a", "q")

		got := fix.interactive(t, console, distfiles)
		if got.status != cli.ExitOK || got.stderr != "" || fix.exists("/etc/eclean/distfiles.exclude") ||
			!strings.Contains(console.Screen.String(),
				"not kept: /etc/eclean/distfiles.exclude: "+cli.Quote(name)+": "+errUnnamed.Error()) {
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
