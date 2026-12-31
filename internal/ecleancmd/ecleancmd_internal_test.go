package ecleancmd

import (
	"bytes"
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/eclean/ecleantest"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	noDistfiles = "No distfiles to remove\n"
	packagesArg = "packages"
	distdir     = "/var/cache/distfiles"
	pkgdir      = "/var/cache/binpkgs"
	// indexed is how glus eclean calls emaint once a binary package is gone.
	indexed = "binhost --fix"
)

// fixture is a system with an installed package, the distfiles of it and of another version, a binary package of
// that other version, and a fake emaint that records its arguments.
type fixture struct {
	tree   *portagetest.Tree
	opts   *options
	called string
}

type result struct {
	stdout, stderr string
	status         int
}

func newFixture(t *testing.T, emaintStatus string) *fixture {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "DISTDIR=\""+distdir+"\"\nPKGDIR=\""+pkgdir+"\"\n")
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{"SRC_URI": "https://example.org/foo-1.tar.gz"})
	tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{"SRC_URI": "https://example.org/foo-2.tar.gz"})
	tree.Installed("app-misc/foo-1", "0", nil)
	tree.File(path.Join(distdir, "foo-1.tar.gz"), "1")
	tree.File(path.Join(distdir, "foo-2.tar.gz"), "12")
	tree.File(path.Join(pkgdir, "app-misc/foo-2.tbz2"),
		string(ecleantest.Xpak(map[string]string{"CATEGORY": "app-misc", "PF": "foo-2"})))

	dir := t.TempDir()
	fix := &fixture{tree: tree, opts: nil, called: filepath.Join(dir, "called")}
	program := fakeprogram.Write(t, dir, "emaint", "echo \"$@\" >"+fix.called+"\nexit "+emaintStatus)

	fix.opts = &options{
		console: nil, root: tree.Dir, exclude: "", what: "", reindex: []string{program, "binhost", "--fix"},
		pretend: false, interactive: false,
	}

	return fix
}

func (f *fixture) run(t *testing.T, args ...string) result {
	t.Helper()

	opts, err := parse(args)
	if err != nil {
		t.Fatal(err)
	}

	opts.root, opts.reindex = f.opts.root, f.opts.reindex

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)

	return result{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

// emaint is how the fake emaint was called, or empty.
func (f *fixture) emaint(t *testing.T) string {
	t.Helper()

	data, err := os.ReadFile(f.called)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	return strings.TrimSpace(string(data))
}

func (f *fixture) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(f.tree.Dir, name))

	return err == nil
}

func (f *fixture) chmod(t *testing.T, name string, mode os.FileMode) {
	t.Helper()

	err := os.Chmod(filepath.Join(f.tree.Dir, name), mode)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPretendListsTheDistfilesAndRemovesNothing(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")

	got := fix.run(t, "-p", "distfiles")

	want := distdir + "/foo-2.tar.gz (2)\nWould remove 1 file, 2\n"
	if got.status != cli.ExitOK || got.stdout != want || got.stderr != "" {
		t.Errorf("glus eclean -p distfiles = %+v; want stdout %q", got, want)
	}

	if !fix.exists(path.Join(distdir, "foo-2.tar.gz")) {
		t.Error("pretend removed foo-2.tar.gz")
	}
}

func TestCleanRemovesTheDistfilesThatNothingFetches(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")

	got := fix.run(t, "distfiles")

	want := distdir + "/foo-2.tar.gz (2)\nRemoved 1 file, 2\n"
	if got.status != cli.ExitOK || got.stdout != want {
		t.Errorf("glus eclean distfiles = %+v; want stdout %q", got, want)
	}

	if fix.exists(path.Join(distdir, "foo-2.tar.gz")) || !fix.exists(path.Join(distdir, "foo-1.tar.gz")) {
		t.Error("glus eclean distfiles did not remove foo-2.tar.gz alone")
	}

	if called := fix.emaint(t); called != "" {
		t.Errorf("glus eclean distfiles ran emaint %s", called)
	}

	got = fix.run(t, "distfiles")
	if got.status != cli.ExitOK || got.stdout != noDistfiles {
		t.Errorf("glus eclean distfiles again = %+v", got)
	}
}

func TestCleanBringsTheIndexOfTheBinaryPackagesUpToDate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		emaint, called string
		args           []string
		status         int
		removed        bool
	}{
		{emaint: "0", args: []string{packagesArg}, called: indexed, status: cli.ExitOK, removed: true},
		{emaint: "0", args: []string{"-p", packagesArg}, called: "", status: cli.ExitOK, removed: false},
		{emaint: "1", args: []string{packagesArg}, called: indexed, status: exitFailed, removed: true},
	} {
		fix := newFixture(t, test.emaint)

		got := fix.run(t, test.args...)
		if got.status != test.status || !strings.HasPrefix(got.stdout, pkgdir+"/app-misc/foo-2.tbz2 (") {
			t.Errorf("%v: %+v", test.args, got)
		}

		if called := fix.emaint(t); called != test.called {
			t.Errorf("%v: emaint %q; want %q", test.args, called, test.called)
		}

		if removed := !fix.exists(path.Join(pkgdir, "app-misc/foo-2.tbz2")); removed != test.removed {
			t.Errorf("%v: removed %t; want %t", test.args, removed, test.removed)
		}

		if failed := strings.Contains(got.stderr, errEmaint.Error()); failed != (test.status == exitFailed) {
			t.Errorf("%v: stderr %q", test.args, got.stderr)
		}
	}
}

// stoppingWriter keeps what it is given and ends a run at the first of it, as Ctrl-C does once a file is gone.
type stoppingWriter struct {
	stop    context.CancelFunc
	written []byte
}

func (w *stoppingWriter) Write(data []byte) (int, error) {
	w.stop()

	w.written = append(w.written, data...)

	return len(data), nil
}

func TestAStoppedRunLeavesTheOtherFiles(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ what, dir, first, second, want, called string }{
		{
			what: distfiles, dir: distdir, first: abc, second: "foo-2.tar.gz", called: "",
			want: distdir + "/" + abc + " (1)\nRemoved 1 file, 1\n",
		},
		{
			what: packagesArg, dir: pkgdir, first: "app-misc/bar-1.tbz2", second: "app-misc/foo-2.tbz2",
			called: indexed, want: pkgdir + "/app-misc/bar-1.tbz2 (1)\nRemoved 1 file, 1\n",
		},
	} {
		fix := newFixture(t, "0")
		fix.tree.File(path.Join(test.dir, test.first), "1")

		opts, err := parse([]string{test.what})
		if err != nil {
			t.Fatal(err)
		}

		opts.root, opts.reindex = fix.opts.root, fix.opts.reindex

		ctx, cancel := context.WithCancel(t.Context())
		stdout := &stoppingWriter{stop: cancel, written: nil}

		var stderr bytes.Buffer

		status := run(ctx, opts, stdout, &stderr)
		if status != cli.ExitIncomplete || string(stdout.written) != test.want ||
			!strings.HasSuffix(stderr.String(), "glus eclean: remove the "+test.what+": context canceled\n") {
			t.Errorf("%s: status %d, stdout %q, stderr %q", test.what, status, string(stdout.written), stderr.String())
		}

		if fix.exists(path.Join(test.dir, test.first)) || !fix.exists(path.Join(test.dir, test.second)) {
			t.Errorf("%s: the run did not stop after its first file", test.what)
		}

		// The index is brought up to date all the same: a package of it is gone.
		if called := fix.emaint(t); called != test.called {
			t.Errorf("%s: emaint %q; want %q", test.what, called, test.called)
		}
	}
}

// The accounts of the group portage choose the names of DISTDIR and PKGDIR.
func TestTheNamesOfWhatStaysDoNotCommandTheTerminal(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root removes files from a directory that it cannot write")
	}

	const hostile = "a\x1b[2J.tbz2"

	for _, test := range []struct{ what, dir, want string }{
		{what: distfiles, dir: distdir, want: `glus eclean: $'remove ` + distdir + `/a\x1b[2J.tbz2: `},
		{what: packagesArg, dir: pkgdir, want: `glus eclean: $'` + pkgdir + `/a\x1b[2J.tbz2 is not a valid binary package: `},
	} {
		fix := newFixture(t, "0")
		fix.tree.File(path.Join(test.dir, hostile), "1")

		fix.chmod(t, test.dir, 0o500)
		got := fix.run(t, test.what)
		fix.chmod(t, test.dir, 0o700)

		if !strings.Contains(got.stderr, test.want) || strings.Contains(got.stderr, "\x1b") {
			t.Errorf("%s: stderr %q; want %q", test.what, got.stderr, test.want)
		}
	}
}

func TestTheExclusionFileKeepsWhatItNames(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.tree.File("/etc/eclean/distfiles.exclude", "app-misc/foo\n")

	got := fix.run(t, "-p", "distfiles")
	if got.status != cli.ExitOK || got.stdout != noDistfiles {
		t.Errorf("with the exclusion file of the system: %+v", got)
	}

	other := filepath.Join(t.TempDir(), "exclude")

	err := os.WriteFile(other, []byte("^foo-2\\.\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	got = fix.run(t, "-p", "--exclude-file", other, "distfiles")
	if got.status != cli.ExitOK || got.stdout != noDistfiles {
		t.Errorf("with -e: %+v", got)
	}

	got = fix.run(t, "-p", "-e", other+".absent", "distfiles")
	if got.status != cli.ExitUsage || !strings.Contains(got.stderr, "read the exclusions") {
		t.Errorf("with a missing -e file: %+v", got)
	}
}

func TestInvalidUTF8InAnExclusionStopsDistfileRemoval(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.tree.File("/etc/eclean/distfiles.exclude", "broken\xff\n")

	got := fix.run(t, distfiles)
	if got.status != cli.ExitIncomplete || got.stdout != "" || !strings.Contains(got.stderr, `broken\xff`) ||
		!fix.exists(path.Join(distdir, "foo-2.tar.gz")) {
		t.Errorf("glus eclean distfiles with invalid UTF-8 in the exclusion file = %+v", got)
	}
}

func TestCleanRefusesWhatIsNotMounted(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		point, what string
		refused     bool
	}{
		{point: distdir, what: whatDistfiles, refused: true},
		// The repositories tell what the packages that the exclusions keep fetch.
		{point: portagetest.MainLocation, what: whatDistfiles, refused: true},
		{point: pkgdir, what: whatDistfiles, refused: false},
		{point: pkgdir, what: whatPackages, refused: true},
		{point: portagetest.MainLocation, what: whatPackages, refused: false},
	} {
		fix := newFixture(t, "0")
		fix.tree.File("/etc/fstab", "server:/share "+test.point+" nfs noauto 0 0\n")

		got := fix.run(t, "-p", test.what)

		status, stderr := cli.ExitOK, ""
		if test.refused {
			status, stderr = cli.ExitIncomplete, "glus eclean: "+test.point+" "+fstab.ErrNotMounted.Error()+"\n"
		}

		if got.status != status || got.stderr != stderr || (got.stdout == "") != test.refused {
			t.Errorf(
				"%s with %s not mounted = %+v; want status %d, stderr %q",
				test.what,
				test.point,
				got,
				status,
				stderr,
			)
		}
	}
}

func TestRunTellsTheUsage(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{}, {"sources"}, {"distfiles", packagesArg}, {"--unknown", packagesArg}} {
		var stdout, stderr bytes.Buffer
		if status := Run(t.Context(), args, &stdout, &stderr); status != cli.ExitUsage ||
			!strings.Contains(stderr.String(), "usage: glus eclean") {
			t.Errorf("Run(%q) = %d, %q", args, status, stderr.String())
		}
	}

	var stdout, stderr bytes.Buffer
	if status := Run(t.Context(), []string{"--help"}, &stdout, &stderr); status != cli.ExitOK ||
		!strings.HasPrefix(stdout.String(), "usage: glus eclean") {
		t.Errorf("Run(--help) = %d, %q", status, stdout.String())
	}
}
