package qcheckcmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // The checksum that Portage records.
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rootFlag      = "--root"
	protectedFlag = "--protected"
	gentooLeftOut = "below CONFIG_PROTECT"
	changedData   = "app-misc/bad-1: /usr/share/bad/data: content changed\n"
	goneDir       = "app-misc/bad-1: /usr/share/bad/gone: missing, with 2 paths recorded below it\n"
	maskedConf    = "app-misc/bad-1: /etc/env.d/50bad: content changed\n"
	editedConf    = "app-misc/bad-1: /etc/bad.conf: content changed\n"
	rebuilt       = "app-misc/bad-1: /usr/share/bad/cache-1: content changed\n"
	rulesDir      = "/etc/portage/lostfiles.rules/app-misc/bad.conf"
	goodData      = "/usr/share/good/data"
	goodName      = "good"
)

// stamp is the modification time of the recorded files.
var stamp = time.Unix(1_700_000_000, 0) //nolint:gochecknoglobals // A fixed time shared by the tests.

// recorded writes a file with content and returns the CONTENTS line that records it with the checksum of shipped.
func recorded(t *testing.T, tree *portagetest.Tree, name, content, shipped string) string {
	t.Helper()

	tree.File(name, content)

	err := os.Chtimes(filepath.Join(tree.Dir, name), stamp, stamp)
	if err != nil {
		t.Fatal(err)
	}

	sum := md5.Sum([]byte(shipped)) //nolint:gosec // The checksum that Portage records.

	return fmt.Sprintf("obj %s %x %d", name, sum, stamp.Unix())
}

// system is a tree with a package as recorded and another with a changed file, a missing directory, two edited
// configuration files, one below CONFIG_PROTECT and one below CONFIG_PROTECT_MASK, and a cache that a rule of
// lostfiles expects to be written again.
func system(t *testing.T) string {
	t.Helper()

	tree := portagetest.New(t)
	tree.File("/usr/share/portage/config/make.globals", "CONFIG_PROTECT=\"/etc\"\nCONFIG_PROTECT_MASK=\"/etc/env.d\"\n")

	vdbtest.Install(t, tree.Dir, "app-misc/good-1", "0", "dir /usr/share/good",
		recorded(t, tree, goodData, "good\n", "good\n"))
	vdbtest.Install(t, tree.Dir, "app-misc/bad-1", "0", "dir /usr/share/bad",
		recorded(t, tree, "/usr/share/bad/data", "changed\n", "shipped\n"),
		"dir /usr/share/bad/gone", "obj /usr/share/bad/gone/a 0123456789abcdef0123456789abcdef 1",
		"sym /usr/share/bad/gone/b -> a 1",
		recorded(t, tree, "/etc/bad.conf", "edited\n", "shipped\n"),
		recorded(t, tree, "/etc/env.d/50bad", "edited\n", "shipped\n"),
		recorded(t, tree, "/usr/share/bad/cache-1", "rebuilt\n", "shipped\n"))
	tree.File(rulesDir, "[app-misc/bad]\n/usr/share/bad/cache-${PV}\n")

	return tree.Dir
}

func TestQcheck(t *testing.T) {
	t.Parallel()

	dir := system(t)

	for _, test := range []struct {
		out, summary string
		args         []string
		status       int
	}{
		{
			args: nil, status: cli.ExitFound, out: changedData + goneDir + maskedConf,
			summary: "9 paths of 2 packages checked, 5 paths of 1 package differ, 1 path below CONFIG_PROTECT left out, " +
				"1 changed file that rules expect left out",
		},
		{
			args: []string{protectedFlag}, status: cli.ExitFound, out: changedData + goneDir + editedConf + maskedConf,
			summary: "10 paths of 2 packages checked, 6 paths of 1 package differ, 1 changed file that rules expect left out",
		},
		// Without checksums, the files keep their recorded times.
		{
			args: []string{"--no-checksum"}, status: cli.ExitFound, out: goneDir,
			summary: "9 paths of 2 packages checked, 3 paths of 1 package differ, 1 path below CONFIG_PROTECT left out",
		},
		{args: []string{goodName}, status: cli.ExitOK, out: "", summary: "2 paths of 1 package checked"},
		{
			args: []string{"--no-mtime", "=app-misc/bad-1", "--no-checksum"}, status: cli.ExitFound, out: goneDir,
			summary: "7 paths of 1 package checked, 3 paths of 1 package differ, 1 path below CONFIG_PROTECT left out",
		},
		{
			args: []string{"--no-rules"}, status: cli.ExitFound, out: changedData + goneDir + maskedConf + rebuilt,
			summary: "9 paths of 2 packages checked, 6 paths of 1 package differ, 1 path below CONFIG_PROTECT left out",
		},
	} {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), append([]string{rootFlag, dir}, test.args...), &stdout, &stderr)
		if status != test.status || stdout.String() != test.out ||
			stderr.String() != "glus qcheck: "+test.summary+"\n" {
			t.Errorf("glus qcheck %q = %d\n%s%s\nwant %d\n%sglus qcheck: %s", test.args, status, stdout.String(),
				stderr.String(), test.status, test.out, test.summary)
		}
	}
}

func TestQcheckRefuses(t *testing.T) {
	t.Parallel()

	dir := system(t)

	for _, test := range []struct {
		message string
		args    []string
	}{
		{args: []string{"other"}, message: "glus qcheck: no installed package matches other\n"},
		{args: []string{">=app-misc/"}, message: "glus qcheck: package: "},
		{args: []string{"--quick"}, message: "glus qcheck: flag provided but not defined: -quick\n\nusage: glus qcheck"},
		{args: []string{rootFlag, filepath.Join(dir, "none")}, message: "glus qcheck: open root: "},
	} {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), append([]string{rootFlag, dir}, test.args...), &stdout, &stderr)
		if status != cli.ExitUsage || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), test.message) {
			t.Errorf("glus qcheck %q = %d, %q, %q; want %d and %q", test.args, status, stdout.String(),
				stderr.String(), cli.ExitUsage, test.message)
		}
	}
}

func TestQcheckTellsThatTheTreeIsNotMounted(t *testing.T) {
	t.Parallel()

	// The repositories, with the profile that sets CONFIG_PROTECT, are shared over NFS and mounted on demand.
	dir := system(t)
	vdbtest.File(t, dir, "/etc/fstab", "server:/var/db/repos /var/db/repos nfs noauto 0 0\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, dir, goodName}, &stdout, &stderr)
	if status != cli.ExitUsage || stderr.String() != "glus qcheck: read CONFIG_PROTECT: /var/db/repos "+
		fstab.ErrNotMounted.Error()+"\n" {
		t.Errorf("Run() with the tree not mounted = %d, stderr %q", status, stderr.String())
	}

	stderr.Reset()

	// Without CONFIG_PROTECT, nothing of the tree is needed.
	status = Run(t.Context(), []string{rootFlag, dir, protectedFlag, goodName}, &stdout, &stderr)
	if status != cli.ExitOK {
		t.Errorf("Run(%s) with the tree not mounted = %d, stderr %q", protectedFlag, status, stderr.String())
	}
}

// A repository that the profile does not need does not keep the check from its work while it is not mounted.
func TestQcheckNeedsOnlyTheTreeOfTheProfile(t *testing.T) {
	t.Parallel()

	dir := system(t)
	vdbtest.File(t, dir, "/etc/portage/repos.conf/shared.conf", "[shared]\nlocation = /srv/overlay\n")
	vdbtest.Dir(t, dir, "/srv/overlay")
	vdbtest.File(t, dir, "/etc/fstab", "server:/srv/overlay /srv/overlay nfs noauto 0 0\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, dir, goodName}, &stdout, &stderr)
	if status != cli.ExitOK {
		t.Errorf("Run() with another repository not mounted = %d, stderr %q", status, stderr.String())
	}
}

func TestQcheckHelp(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{"--help"}, &stdout, &stderr)
	if status != cli.ExitOK || stdout.String() != usage || stderr.Len() != 0 {
		t.Errorf("glus qcheck --help = %d, %q, %q", status, stdout.String(), stderr.String())
	}
}

func TestQcheckTellsWhatItCouldNotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	dir := system(t)

	err := os.Chmod(filepath.Join(dir, "usr", "share", "good", "data"), 0)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, dir, goodName}, &stdout, &stderr)

	want := "glus qcheck: app-misc/good-1: open " + goodData + ": permission denied\n" +
		"glus qcheck: 2 paths of 1 package checked; incomplete\n"
	if status != cli.ExitIncomplete || stdout.Len() != 0 || stderr.String() != want {
		t.Errorf("glus qcheck = %d, %q, %q; want %d and %q", status, stdout.String(), stderr.String(),
			cli.ExitIncomplete, want)
	}
}

func TestQcheckTellsAnInterruptionOnce(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	report := newReporter(bufio.NewWriter(&stdout), &stderr, 2, gentooLeftOut)

	for _, name := range []string{"app-misc/a-1", "app-misc/b-1"} {
		cpv, err := atom.ParseCPV(name)
		if err != nil {
			t.Fatal(err)
		}

		report.add(result{
			err:      fmt.Errorf("verify %s: %w", name, context.Canceled),
			pkg:      vdb.Package{CPV: cpv, Slot: atom.Slot{Main: "0", Sub: ""}, Repo: ""}.Neutral(),
			verified: pkgdb.Verified{},
			expected: 0,
		})
	}

	want := "glus qcheck: interrupted\nglus qcheck: 0 paths of 2 packages checked; incomplete\n"
	if status := report.finish(); status != cli.ExitIncomplete || stdout.Len() != 0 || stderr.String() != want {
		t.Errorf("finish() = %d, %q, %q; want %d and %q", status, stdout.String(), stderr.String(),
			cli.ExitIncomplete, want)
	}
}

func TestQcheckSummaryOfOneDifference(t *testing.T) {
	t.Parallel()

	cpv, err := atom.ParseCPV("app-misc/a-1")
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	report := newReporter(bufio.NewWriter(&stdout), &stderr, 1, gentooLeftOut)
	report.add(result{
		err: nil, pkg: vdb.Package{CPV: cpv, Slot: atom.Slot{Main: "0", Sub: ""}, Repo: ""}.Neutral(),
		verified: pkgdb.Verified{
			Differences: []pkgdb.Difference{{
				Found: "", Entry: pkgdb.Entry{Path: "/a", Target: "", MD5: "", MTime: 1, Type: pkgdb.Obj}, Below: 0,
				Change: pkgdb.MTime,
			}},
			Checked: 1, Skipped: 0, Malformed: 0, Unrecorded: 0,
		},
		expected: 0,
	})

	status := report.finish()

	err = report.out.Flush()
	if err != nil {
		t.Fatal(err)
	}

	want := "app-misc/a-1: /a: modification time changed\n"
	if status != cli.ExitFound || stdout.String() != want ||
		stderr.String() != "glus qcheck: 1 path of 1 package checked, 1 path of 1 package differs\n" {
		t.Errorf("finish() = %d, %q, %q", status, stdout.String(), stderr.String())
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		found, want string
		entry       pkgdb.Entry
		below       int
		change      pkgdb.Change
	}{
		{
			found: "", entry: pkgdb.Entry{Path: "/d", Target: "", MD5: "", MTime: 0, Type: pkgdb.Dir}, below: 0,
			change: pkgdb.Missing, want: "missing",
		},
		{
			found: "a file", entry: pkgdb.Entry{Path: "/d", Target: "", MD5: "", MTime: 0, Type: pkgdb.Dir}, below: 2,
			change: pkgdb.WrongType, want: "a file, not a directory, with 2 paths recorded below it missing",
		},
		{
			found: "", entry: pkgdb.Entry{Path: "/f", Target: "", MD5: "", MTime: 1, Type: pkgdb.Obj}, below: 0,
			change: pkgdb.Checksum, want: "content changed",
		},
		{
			found: "new\n", entry: pkgdb.Entry{Path: "/l", Target: "old", MD5: "", MTime: 1, Type: pkgdb.Sym}, below: 0,
			change: pkgdb.Target, want: `links to $'new\x0a', not old`,
		},
		{
			found: "open /f: permission denied", entry: pkgdb.Entry{Path: "/f", Target: "", MD5: "", MTime: 1, Type: pkgdb.Obj},
			below: 0, change: pkgdb.Unreadable, want: "open /f: permission denied",
		},
	} {
		difference := pkgdb.Difference{Found: test.found, Entry: test.entry, Below: test.below, Change: test.change}
		if got := describe(difference); got != test.want {
			t.Errorf("describe(%+v) = %q; want %q", difference, got, test.want)
		}
	}
}

func TestQcheckNeedsValidRules(t *testing.T) {
	t.Parallel()

	dir := system(t)
	vdbtest.File(t, dir, rulesDir, "[app-misc/bad]\nrelative\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, dir}, &stdout, &stderr)
	if status != cli.ExitUsage ||
		!strings.HasPrefix(stderr.String(), "glus qcheck: read the rules of glus lostfiles: ") {
		t.Errorf("glus qcheck = %d, %q, %q; want %d", status, stdout.String(), stderr.String(), cli.ExitUsage)
	}

	stderr.Reset()

	status = Run(t.Context(), []string{rootFlag, dir, "--no-rules", goodName}, &stdout, &stderr)
	if status != cli.ExitOK {
		t.Errorf("glus qcheck --no-rules = %d, %q; want %d", status, stderr.String(), cli.ExitOK)
	}
}
