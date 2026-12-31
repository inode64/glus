package perlcleanercmd

import (
	"bytes"
	"context"
	"debug/elf"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/revdep/revdeptest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	oldPerl = "/usr/lib64/perl5/vendor_perl/5.42/"
	hand    = oldPerl + "Hand.pm"
	ioctl   = oldPerl + "asm/ioctl.ph"
	// emergeArgs are those of the tests after --, with two of binary packages.
	emergeArgs = "-v -k --usepkg --exclude=app-misc/x"
	// sourceOptions are options without those of binary packages.
	sourceOptions = "-v --exclude=app-misc/x"
	deselect      = "|--ask=n " + emergeArgs + " --deselect -- perl-core/File-Temp"
	virtuals      = "|--ask=n --keep-going " + emergeArgs + " --update --oneshot -- virtual/perl-File-Temp"
	rebuild       = " --oneshot --backtrack=200 --selective=n -- dev-perl/Old:0 perl-core/File-Temp:0 " +
		"virtual/perl-File-Temp:0"
	// makeConf are the defaults of make.conf; sourceDefaults, those that the rebuild keeps.
	makeConf       = "--jobs=3 -gK --usepkg --getbinpkg=y"
	sourceDefaults = "--jobs=3"
	failed         = 7
	jobs           = "--jobs=2"
)

// fixture is a system after a Perl update: a module of the old Perl, a perl-core package and its virtual, and
// files left in the directory of the old Perl; with a fake perl, and a fake emerge that records its calls.
type fixture struct {
	tree   *portagetest.Tree
	opts   *options
	called string
}

type result struct {
	stdout, stderr string
	status         int
}

// newFixture fakes an emerge that fails when its arguments contain fails, and a perl that runs script.
func newFixture(t *testing.T, fails, script string) *fixture {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "EMERGE_DEFAULT_OPTS=\""+makeConf+"\"\n")
	vdbtest.Install(t, tree.Dir, "dev-perl/Old-1", "0", "obj "+oldPerl+"Old.pm 0 1")
	vdbtest.Install(t, tree.Dir, "perl-core/File-Temp-0.23", "0", "obj "+oldPerl+"File/Temp.pm 0 1")
	vdbtest.Install(t, tree.Dir, "virtual/perl-File-Temp-0.23", "0")
	tree.File(hand, "")
	tree.File(ioctl, "")

	dir := t.TempDir()
	fix := &fixture{tree: tree, opts: nil, called: filepath.Join(dir, "called")}
	perl := fakeprogram.Write(t, dir, "perl", script)
	emerge := fakeprogram.Write(t, dir, "emerge", `printf '%s|%s\n' "$EMERGE_DEFAULT_OPTS" "$*" >>`+fix.called+`
case "$*" in *`+fails+`*) exit 7 ;; esac`)

	fix.opts = &options{
		root: tree.Dir, perl: []string{perl}, program: emerge, emerge: nil, environ: []string{"PATH=/usr/bin:/bin"},
		pretend: false,
	}

	return fix
}

// perl5_44 is a perl script that tells of Perl 5.44.
const perl5_44 = `printf '5.44\nx86_64-linux-thread-multi\nlinux\n'`

func (f *fixture) run(t *testing.T, args ...string) result {
	t.Helper()

	// parse reads the word before those after --: nilaway wants it from a slice that is not nil.
	opts, err := parse(append([]string{}, args...))
	if err != nil {
		t.Fatal(err)
	}

	opts.root, opts.perl, opts.program, opts.environ = f.opts.root, f.opts.perl, f.opts.program, f.opts.environ

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)

	return result{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

// calls are those of the fake emerge: its EMERGE_DEFAULT_OPTS, a bar, and its arguments.
func (f *fixture) calls(t *testing.T) []string {
	t.Helper()

	data, err := os.ReadFile(f.called)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	return slices.Collect(func(yield func(string) bool) {
		for line := range strings.Lines(string(data)) {
			if !yield(strings.TrimSuffix(line, "\n")) {
				return
			}
		}
	})
}

func (f *fixture) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(f.tree.Dir, name))

	return err == nil
}

func TestCleanRunsTheEmergesOfPerlCleanerAndRemovesTheKnownLeftovers(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)

	got := fix.run(t, slices.Concat([]string{"--"}, strings.Fields(emergeArgs))...)
	if got.status != cli.ExitOK || got.stderr != "" {
		t.Errorf("glus perl-cleaner = %+v", got)
	}

	want := []string{deselect, virtuals, sourceDefaults + "|--ask=n --keep-going " + sourceOptions + rebuild}
	if calls := fix.calls(t); !slices.Equal(calls, want) {
		t.Errorf("emerge calls %q; want %q", calls, want)
	}

	if !strings.HasSuffix(got.stdout, "Files that remain of other Perls, installed by hand or edited:\n  "+hand+
		"\n  "+ioctl+" (known, removed)\n") {
		t.Errorf("stdout %q", got.stdout)
	}

	if fix.exists(ioctl) || !fix.exists(hand) {
		t.Error("glus perl-cleaner did not remove the known leftover alone")
	}
}

func TestCleanKeepsFilesWhoseNamesEndLikeKnownLeftovers(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)

	const (
		custom = oldPerl + "runtime.ph"
		index  = oldPerl + "MyPDL/Index.pod"
	)

	fix.tree.File(custom, "local")
	fix.tree.File(index, "local")

	got := fix.run(t)

	want := "  " + hand + "\n  " + index + "\n  " + ioctl + " (known, removed)\n  " + custom + "\n"
	if got.status != cli.ExitOK || got.stderr != "" || !strings.HasSuffix(got.stdout, want) ||
		!fix.exists(custom) || !fix.exists(index) || fix.exists(ioctl) {
		t.Errorf("glus perl-cleaner = %+v, kept both local files: %t", got, fix.exists(custom) && fix.exists(index))
	}
}

// leftoverWriter acts between the report of the hand-installed module and the removal of the header.
type leftoverWriter struct {
	after  func()
	output []byte
}

func (w *leftoverWriter) Write(data []byte) (int, error) {
	if string(data) == "  "+hand+"\n" {
		w.after()
	}

	w.output = append(w.output, data...)

	return len(data), nil
}

func TestCleanStopsBeforeRemovingTheNextLeftover(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	stdout := &leftoverWriter{output: nil, after: cancel}

	var stderr bytes.Buffer

	status := run(ctx, fix.opts, stdout, &stderr)
	if status != cli.ExitIncomplete || stderr.String() != "glus perl-cleaner: context canceled\n" ||
		!bytes.HasSuffix(stdout.output, []byte("  "+hand+"\n")) || !fix.exists(ioctl) {
		t.Errorf(
			"status %d, stdout %q, stderr %q, kept header %t",
			status,
			stdout.output,
			stderr.String(),
			fix.exists(ioctl),
		)
	}
}

func TestCleanDoesNotClaimARemovalByAnotherProcess(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)
	stdout := &leftoverWriter{output: nil, after: func() {
		err := os.Remove(filepath.Join(fix.tree.Dir, ioctl))
		if err != nil {
			t.Fatal(err)
		}
	}}

	var stderr bytes.Buffer

	status := run(t.Context(), fix.opts, stdout, &stderr)
	if status != cli.ExitOK || stderr.Len() != 0 || !bytes.HasSuffix(stdout.output, []byte("  "+hand+"\n")) ||
		fix.exists(ioctl) {
		t.Errorf("status %d, stdout %q, stderr %q", status, stdout.output, stderr.String())
	}
}

func TestTheLeftoversAreThoseThatTheRebuildLeaves(t *testing.T) {
	t.Parallel()

	// The module of the old Perl is installed there until the rebuild replaces its package, which takes the known
	// file away too.
	fix := newFixture(t, "never", perl5_44)
	fix.tree.File(oldPerl+"Old.pm", "")
	fix.opts.program = fakeprogram.Write(t, t.TempDir(), "emerge", `case "$*" in *--selective=n*) rm `+
		filepath.Join(fix.tree.Dir, oldPerl+"Old.pm")+" "+filepath.Join(fix.tree.Dir, ioctl)+` ;; esac`)

	got := fix.run(t)
	if got.status != cli.ExitOK || got.stderr != "" ||
		!strings.HasSuffix(got.stdout, "Files that remain of other Perls, installed by hand or edited:\n  "+hand+"\n") {
		t.Errorf("glus perl-cleaner = %+v", got)
	}
}

func TestPretendAsksEmergeToPretendAndRemovesNothing(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)

	got := fix.run(t, "-p")
	if got.status != cli.ExitOK || !strings.HasSuffix(got.stdout, ioctl+" (known, would be removed)\n") {
		t.Errorf("glus perl-cleaner -p = %+v", got)
	}

	for _, call := range fix.calls(t) {
		if !strings.Contains(call, " --pretend -- ") {
			t.Errorf("emerge %q", call)
		}
	}

	if !fix.exists(ioctl) {
		t.Error("pretend removed a leftover")
	}
}

func TestTheDefaultsOfTheEnvironmentComeFirst(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)
	fix.opts.environ = append(fix.opts.environ, "EMERGE_DEFAULT_OPTS=-j4k --usepkgonly")

	if got := fix.run(t); got.status != cli.ExitOK {
		t.Errorf("glus perl-cleaner = %+v", got)
	}

	calls := fix.calls(t)
	if len(calls) != 3 || !strings.HasPrefix(calls[0], "-j4k --usepkgonly|") ||
		!strings.HasPrefix(calls[2], "-j4|--ask=n --keep-going --oneshot ") {
		t.Errorf("emerge calls %q", calls)
	}
}

func TestAFailedEmergeEndsTheCleaningAfterTheRebuild(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		fails   string
		calls   int
		removed bool
	}{
		// perl-cleaner goes on after the deselection and the update of the virtuals fail.
		{fails: "--deselect", calls: 3, removed: true},
		{fails: "--update", calls: 3, removed: true},
		{fails: "--selective", calls: 3, removed: false},
	} {
		fix := newFixture(t, test.fails, perl5_44)

		got := fix.run(t)
		if got.status != failed {
			t.Errorf("%s: status %d", test.fails, got.status)
		}

		if calls := fix.calls(t); len(calls) != test.calls {
			t.Errorf("%s: emerge calls %q", test.fails, calls)
		}

		if removed := !fix.exists(ioctl); removed != test.removed {
			t.Errorf("%s: removed %t; want %t", test.fails, removed, test.removed)
		}
	}
}

func TestIncompletePerlRecordsStopCleanup(t *testing.T) {
	t.Parallel()

	const contents = "/var/db/pkg/dev-perl/Old-1/CONTENTS"

	for _, missing := range []bool{false, true} {
		fix := newFixture(t, "never", perl5_44)
		want := "glus perl-cleaner: dev-perl/Old-1: malformed CONTENTS line\n"

		if missing {
			err := os.Remove(filepath.Join(fix.tree.Dir, contents))
			if err != nil {
				t.Fatal(err)
			}

			vdbtest.Link(t, fix.tree.Dir, contents, "gone")
			want = "glus perl-cleaner: read contents of dev-perl/Old-1: open " + contents + ": no such file or directory\n"
		} else {
			fix.tree.File(contents, "obj "+ioctl+" 0 1")
		}

		got := fix.run(t)
		if got.status != cli.ExitIncomplete || got.stdout != "" || got.stderr != want ||
			len(fix.calls(t)) != 0 || !fix.exists(ioctl) {
			t.Errorf("missing %t: got %+v, calls %q, header kept %t", missing, got, fix.calls(t), fix.exists(ioctl))
		}
	}
}

func TestSimilarNamesDoNotRequireAPerlRebuild(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	vdbtest.Install(t, tree.Dir, "app-misc/docs-1", "0", "obj /usr/share/perl5-doc/examples/Hello.pm 0 1")
	vdbtest.Install(t, tree.Dir, "app-misc/tool-1", "0", "obj /usr/bin/tool 0 1")
	revdeptest.Object(t, tree.Dir, "/usr/bin/tool", elf.ELFCLASS64, "", "libotherlibperl.so.1", "libperl.so.1-helper")

	fix := newFixture(t, "never", perl5_44)
	fix.opts.root = tree.Dir

	got := fix.run(t)
	if got.status != cli.ExitOK || got.stdout != "No package needs to be built again\n" ||
		got.stderr != "" || len(fix.calls(t)) != 0 {
		t.Errorf("got %+v, calls %q", got, fix.calls(t))
	}
}

func TestNothingToRebuildRunsNoEmerge(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	vdbtest.Install(t, tree.Dir, "dev-perl/Current-1", "0", "obj /usr/lib64/perl5/vendor_perl/5.44/Current.pm 0 1")

	fix := newFixture(t, "never", perl5_44)
	fix.opts.root = tree.Dir

	got := fix.run(t)
	if got.status != cli.ExitOK || got.stdout != "No package needs to be built again\n" {
		t.Errorf("glus perl-cleaner = %+v", got)
	}

	if calls := fix.calls(t); len(calls) != 0 {
		t.Errorf("emerge calls %q", calls)
	}
}

func TestALeftoverThatStaysFailsTheCleaning(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root removes a file of a directory it cannot write")
	}

	fix := newFixture(t, "never", perl5_44)
	dir := filepath.Join(fix.tree.Dir, filepath.Dir(ioctl))

	err := os.Chmod(dir, 0o500) //nolint:gosec // Read but not written, it must be listed still.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		err := os.Chmod(dir, 0o700) //nolint:gosec // The test removes its directory.
		if err != nil {
			t.Error(err)
		}
	})

	got := fix.run(t)
	if got.status != exitFailed || !strings.Contains(got.stderr, "permission denied") ||
		strings.Contains(got.stdout, "removed") {
		t.Errorf("glus perl-cleaner = %+v", got)
	}
}

func TestPerlMustTellOfItself(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		"exit 1":                     "run perl",
		`printf '5.44\nlinux\n'`:     errPerl.Error(),
		`printf '\nx86_64\nlinux\n'`: errPerl.Error(),
	} {
		fix := newFixture(t, "never", script)

		got := fix.run(t)
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stderr, want) {
			t.Errorf("%s: %+v", script, got)
		}

		if calls := fix.calls(t); len(calls) != 0 {
			t.Errorf("%s: emerge calls %q", script, calls)
		}
	}
}

func TestWithoutPerlThereIsNothingToClean(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "never", perl5_44)
	fix.opts.perl = []string{"glus-test-perl-that-is-not-installed"}

	got := fix.run(t)
	if got.status != cli.ExitOK || got.stdout != "Perl is not installed: nothing to clean\n" || got.stderr != "" {
		t.Errorf("glus perl-cleaner = %+v", got)
	}

	if calls := fix.calls(t); len(calls) != 0 || !fix.exists(ioctl) {
		t.Errorf("emerge calls %q, leftover removed %t", calls, !fix.exists(ioctl))
	}
}

func TestSourceOnlyLeavesOutTheOptionsOfBinaryPackages(t *testing.T) {
	t.Parallel()

	got := sourceOnly([]string{
		"-v", "-gk", "-Kv", "-j4", "--usepkg", "--usepkg=y", "--getbinpkgonly", jobs, "-", "--", "n",
		"--keep-going", "--getbinpkg", "--usepkgonly", "-1G", "--usepkg", "y", "--getbinpkg=n", "-k", "n", "-vK", "y",
		"--verbose", "y", "--usepkg-exclude=a/b",
	})

	want := []string{
		"-v", "-v", "-j4", jobs, "-", "--", "n", "--keep-going", "-1", "-v", "--verbose", "y",
		"--usepkg-exclude=a/b",
	}
	if !slices.Equal(got, want) {
		t.Errorf("sourceOnly = %q; want %q", got, want)
	}
}

func TestRunTellsTheUsage(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"world"}, {"--unknown"}, {"-p", jobs}} {
		var stdout, stderr bytes.Buffer
		if status := Run(t.Context(), args, &stdout, &stderr); status != cli.ExitUsage ||
			!strings.Contains(stderr.String(), "usage: glus perl-cleaner") {
			t.Errorf("Run(%q) = %d, %q", args, status, stderr.String())
		}
	}

	var stdout, stderr bytes.Buffer
	if status := Run(t.Context(), []string{"--help"}, &stdout, &stderr); status != cli.ExitOK ||
		!strings.HasPrefix(stdout.String(), "usage: glus perl-cleaner") {
		t.Errorf("Run(--help) = %d, %q", status, stdout.String())
	}
}
