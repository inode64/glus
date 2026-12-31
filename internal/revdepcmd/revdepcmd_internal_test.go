package revdepcmd

import (
	"bytes"
	"debug/elf"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/revdep"
	"github.com/inode64/glus/portage/revdep/revdeptest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// stable makes the ebuild of a test installable.
func stable() map[string]string {
	return map[string]string{"KEYWORDS": "amd64"}
}

const (
	broken  = "/usr/bin/broken"
	gone    = "libgone.so.2"
	brokenP = "app-misc/broken-1"
	// brokenBuilt is an emerge log where building the package of broken took a minute and a half.
	brokenBuilt = "1700000000:  >>> emerge (1 of 1) " + brokenP + " to /\n" +
		"1700000090:  ::: completed emerge (1 of 1) " + brokenP + " to /\n"
)

// fixture is a system with a broken program of an installed package, and a fake emerge that records its
// arguments.
type fixture struct {
	tree   *portagetest.Tree
	opts   *options
	called string
}

func newFixture(t *testing.T, status string) *fixture {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/etc/ld.so.conf", "/usr/lib64\n")
	revdeptest.Object(t, tree.Dir, "/usr/lib64/libc.so.6", elf.ELFCLASS64, "libc.so.6")
	revdeptest.Object(t, tree.Dir, "/usr/bin/fine", elf.ELFCLASS64, "", "libc.so.6")

	dir := t.TempDir()
	fix := &fixture{tree: tree, opts: nil, called: filepath.Join(dir, "called")}

	program := fakeprogram.Write(t, dir, "emerge", "echo \"$@\" >"+fix.called+"\nexit "+status)

	fix.opts = &options{
		console: nil, root: tree.Dir, elsewhere: "",
		search: revdep.Options{SearchDirs: "", SearchDirsMask: "", LibraryMask: ""}, program: program,
		emerge: []string{"-v"}, pretend: false, list: false, interactive: false,
		times: false,
	}

	return fix
}

// breakProgram installs a program of app-misc/broken that needs a library that is gone, with ebuild for vars.
func (f *fixture) breakProgram(t *testing.T, vars map[string]string) {
	t.Helper()

	revdeptest.Object(t, f.tree.Dir, broken, elf.ELFCLASS64, "", "libc.so.6", gone)
	vdbtest.Install(t, f.tree.Dir, brokenP, "0", "dir /usr/bin", "obj "+broken+" 0 1")

	if vars != nil {
		f.tree.Ebuild(portagetest.Main, brokenP, vars)
	}
}

func (f *fixture) run(t *testing.T) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), f.opts, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

// emerged is what the fake emerge got, empty when it did not run.
func (f *fixture) emerged(t *testing.T) string {
	t.Helper()

	data, err := os.ReadFile(f.called)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	return strings.TrimSuffix(string(data), "\n")
}

func TestASoundSystemIsConsistent(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stdout != Consistent+"\n" || stderr != "" || fix.emerged(t) != "" {
		t.Errorf("run() = %d, %q, %q; emerge %q", status, stdout, stderr, fix.emerged(t))
	}
}

func TestTheSlotOfABrokenFileIsBuiltAgain(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.breakProgram(t, stable())

	status, stdout, stderr := fix.run(t)

	want := "--ask=n --keep-going -v --oneshot --complete-graph=y -- app-misc/broken:0"
	if status != cli.ExitOK || fix.emerged(t) != want || stderr != "" {
		t.Errorf("run() = %d, %q; emerge %q, want %q", status, stderr, fix.emerged(t), want)
	}

	if stdout != broken+" ("+brokenP+") needs "+gone+"\nemerge "+want+"\n" {
		t.Errorf("stdout:\n%s", stdout)
	}
}

func TestPretendAsksEmergeToPretend(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.breakProgram(t, stable())
	fix.opts.pretend = true

	if status, _, _ := fix.run(t); status != cli.ExitOK ||
		fix.emerged(t) != "--keep-going -v --oneshot --complete-graph=y --pretend -- app-misc/broken:0" {
		t.Errorf("run() = %d; emerge %q", status, fix.emerged(t))
	}
}

func TestTheStatusOfEmergeIsTheResult(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "4")
	fix.breakProgram(t, stable())

	if status, _, _ := fix.run(t); status != 4 {
		t.Errorf("run() = %d, want the 4 of emerge", status)
	}
}

func TestAListBuildsNothing(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.breakProgram(t, stable())
	fix.opts.list = true

	status, stdout, _ := fix.run(t)
	if status != cli.ExitFound || stdout != broken+" ("+brokenP+") needs "+gone+"\n" || fix.emerged(t) != "" {
		t.Errorf("run() = %d, %q; emerge %q", status, stdout, fix.emerged(t))
	}
}

func TestAliasesOfABrokenFileCountEachOwnerOnce(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.breakProgram(t, stable())
	fix.opts.list = true
	vdbtest.Link(t, fix.tree.Dir, "/bin", "usr/bin")
	vdbtest.Install(t, fix.tree.Dir, brokenP, "0", "obj /bin/broken 0 1", "obj "+broken+" 0 1")
	vdbtest.Install(t, fix.tree.Dir, "app-misc/other-1", "0", "obj "+broken+" 0 1")

	status, stdout, stderr := fix.run(t)

	want := broken + " (" + brokenP + ", app-misc/other-1) needs " + gone + "\n"
	if status != cli.ExitFound || stdout != want || stderr != "" || fix.emerged(t) != "" {
		t.Errorf("run() = %d, %q, %q; emerge %q", status, stdout, stderr, fix.emerged(t))
	}
}

func TestIncompleteContentsCannotRuleOutAnOwner(t *testing.T) {
	t.Parallel()

	for _, line := range []string{"obj " + broken + " 0 1", "obj " + broken + " 0 1\nobj /usr/bin/other"} {
		fix := newFixture(t, "0")
		fix.breakProgram(t, stable())
		fix.tree.File("/var/db/pkg/"+brokenP+"/CONTENTS", line)

		status, stdout, stderr := fix.run(t)

		want := "glus revdep: find the owners of the broken files: " + brokenP + ": malformed CONTENTS line\n"
		if status != cli.ExitIncomplete || stdout != "" || stderr != want || fix.emerged(t) != "" {
			t.Errorf("run() = %d, %q, %q; emerge %q", status, stdout, stderr, fix.emerged(t))
		}
	}
}

func TestTimeTellsHowLongEachPackageTakesToBuild(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	fix.breakProgram(t, stable())
	revdeptest.Object(t, fix.tree.Dir, "/usr/bin/other", elf.ELFCLASS64, "", gone)
	vdbtest.Install(t, fix.tree.Dir, other, "0", "dir /usr/bin", "obj /usr/bin/other 0 1")
	fix.tree.File("/var/log/emerge.log", brokenBuilt)

	fix.opts.list, fix.opts.times = true, true

	status, stdout, stderr := fix.run(t)

	want := broken + " (" + brokenP + ") needs " + gone + "\n/usr/bin/other (" + other + ") needs " + gone + "\n" +
		"  1m30s  " + brokenP + "\nunknown  " + other + "\nBuild time: at least 1m30s\n"
	if status != cli.ExitFound || stdout != want || stderr != "" {
		t.Errorf("run() = %d, %q, %q; want %q", status, stdout, stderr, want)
	}
}

func TestWhatCannotBeInstalledIsLeftOut(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		vars map[string]string
		want string
	}{
		{nil, "glus revdep: Not rebuilt: app-misc/broken:0, which no repository has any more\n"},
		{
			map[string]string{"KEYWORDS": "~amd64"},
			"glus revdep: Not rebuilt: app-misc/broken:0, which has no version that can be installed\n",
		},
	} {
		fix := newFixture(t, "0")
		fix.breakProgram(t, test.vars)

		status, _, stderr := fix.run(t)
		if status != cli.ExitOK || stderr != test.want || fix.emerged(t) != "" {
			t.Errorf("%v: run() = %d, %q; emerge %q", test.vars, status, stderr, fix.emerged(t))
		}
	}
}

func TestAFileOfNoPackageIsReported(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "0")
	revdeptest.Object(t, fix.tree.Dir, "/usr/bin/stray", elf.ELFCLASS64, "", gone)

	status, stdout, _ := fix.run(t)
	if status != cli.ExitOK || stdout != "/usr/bin/stray (no package) needs "+gone+"\n" || fix.emerged(t) != "" {
		t.Errorf("run() = %d, %q; emerge %q", status, stdout, fix.emerged(t))
	}
}

func TestParse(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		err     error
		args    []string
		emerge  []string
		pretend bool
		list    bool
		times   bool
	}{
		{nil, []string{"-p", "--", "-v", "--color", "n"}, []string{"-v", "--color", "n"}, true, false, false},
		{nil, []string{"--root", "/mnt"}, []string{}, false, true, false},
		{nil, []string{"--list"}, []string{}, false, true, false},
		{nil, []string{"-t", "-p"}, []string{}, true, false, true},
		{nil, []string{"--time"}, []string{}, false, false, true},
		// -i lists nothing itself, of another root either.
		{nil, []string{"-i", "--root", "/mnt"}, []string{}, false, false, false},
		{errInteractive, []string{"-i", "-l"}, nil, false, false, false},
		{cli.ErrEmergeArguments, []string{"-p", "app-misc/foo"}, nil, false, false, false},
		{flag.ErrHelp, []string{"--help"}, nil, false, false, false},
	} {
		opts, err := parse(test.args)
		if !errors.Is(err, test.err) {
			t.Errorf("parse(%q) = %v, want %v", test.args, err, test.err)

			continue
		}

		if err == nil && (!slices.Equal(opts.emerge, test.emerge) || opts.pretend != test.pretend ||
			opts.list != test.list || opts.times != test.times) {
			t.Errorf("parse(%q) = %+v", test.args, opts)
		}
	}
}
