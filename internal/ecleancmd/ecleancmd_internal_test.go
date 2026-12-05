package ecleancmd

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/eclean/ecleantest"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	noDistfiles = "No distfiles to remove\n"
	packagesArg = "packages"
	distdir     = "/var/cache/distfiles"
	pkgdir      = "/var/cache/binpkgs"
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
	program := filepath.Join(dir, "emaint")
	script := "#!/bin/sh\necho \"$@\" >" + fix.called + "\nexit " + emaintStatus + "\n"

	err := os.WriteFile(program, []byte(script), 0o700) //nolint:gosec // The fake must run.
	if err != nil {
		t.Fatal(err)
	}

	fix.opts = &options{
		root: tree.Dir, exclude: "", what: "", reindex: []string{program, "binhost", "--fix"}, pretend: false,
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
		{emaint: "0", args: []string{packagesArg}, called: "binhost --fix", status: cli.ExitOK, removed: true},
		{emaint: "0", args: []string{"-p", packagesArg}, called: "", status: cli.ExitOK, removed: false},
		{emaint: "1", args: []string{packagesArg}, called: "binhost --fix", status: exitFailed, removed: true},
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
