package updatecmd

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

const checkSpaceStep = "Check free space"

// spaceFixture is a system whose Portage builds in tmp/portage, keeps the sources in distfiles, with 1.5 GiB free,
// and the binary packages in packages/all, which does not exist yet, with features. It returns the paths whose
// free space the run reads.
func spaceFixture(t *testing.T, command, conf, features string) (*fixture, *[]string) {
	t.Helper()

	fix := commandFixture(t, command, conf)
	fix.write(t, "tmp/portage/.keep", "")
	fix.write(t, "distfiles/.keep", "")
	fix.write(t, "packages/.keep", "")
	fix.setenv(featuresVar, features)
	fix.setenv(tmpdirVar, filepath.Join(fix.dir, "tmp"))
	fix.setenv(distdirVar, filepath.Join(fix.dir, "distfiles"))
	fix.setenv(pkgdirVar, filepath.Join(fix.dir, "packages", "all"))

	var read []string

	fix.sys.freeSpace = func(path string) (float64, error) {
		read = append(read, path)

		if path == filepath.Join(fix.dir, "distfiles") {
			return 1.5 * gib, nil
		}

		return 100 * gib, nil
	}

	return fix, &read
}

func TestTheBuildsWaitForFreeSpace(t *testing.T) {
	t.Parallel()

	fix, read := spaceFixture(t, updateCommand, "", "sandbox buildpkg")

	got := fix.run(t, noSync, noSec, colorOff)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "Not enough free space for the builds, which min_free_gb wants 2 GiB free: "+
		filepath.Join(fix.dir, "distfiles")+" (DISTDIR): 1.5 GiB\n")
	assertContains(t, got.stdout, "  failed: "+checkSpaceStep)
	assertLacks(t, got.stdout, "Fake emerge")

	want := []string{
		filepath.Join(fix.dir, "tmp", "portage"), filepath.Join(fix.dir, "distfiles"),
		filepath.Join(fix.dir, "packages"),
	}
	if !slices.Equal(*read, want) {
		t.Errorf("read %q, want %q", *read, want)
	}
}

func TestEnoughFreeSpaceLetsTheBuildsGoOn(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		command, conf string
		args          []string
	}{
		{command: updateCommand, conf: "min_free_gb: 1\n", args: []string{noSync, noSec}},
		{command: maintainCommand, conf: "", args: []string{"--min-free-gb", "1"}},
	} {
		fix, read := spaceFixture(t, test.command, test.conf, "sandbox")

		got := fix.run(t, append([]string{colorOff}, test.args...)...)
		assertStatus(t, got, 0)
		assertContains(t, got.stdout, "  completed: "+checkSpaceStep, "Free space: "+
			filepath.Join(fix.dir, "tmp", "portage")+" (PORTAGE_TMPDIR): 100.0 GiB, "+
			filepath.Join(fix.dir, "distfiles")+" (DISTDIR): 1.5 GiB\n")

		// Without FEATURES=buildpkg, the builds make no binary packages.
		if len(*read) != 2 {
			t.Errorf("%s: read %q", test.command, *read)
		}
	}
}

func TestTheFreeSpaceCheckCanBeLeftOut(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--min-free-gb", "0"},
		// A pretended run builds nothing.
		{"--pretend"},
	} {
		fix, read := spaceFixture(t, updateCommand, "", "buildpkg")

		got := fix.run(t, append([]string{noSync, noSec, colorOff}, args...)...)
		assertStatus(t, got, 0)
		assertLacks(t, got.stdout, checkSpaceStep)

		if len(*read) > 0 {
			t.Errorf("%q: read %q", args, *read)
		}
	}

	// glus clean builds nothing either.
	fix, _ := spaceFixture(t, cleanCommand, "", "")
	assertStatus(t, fix.run(t, colorOff, "--min-free-gb", "1"), cli.ExitUsage)
}

func TestTheFreeSpaceIsReadWhereTheDirectoriesWillBe(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, maintainCommand, "")
	fix.sys.root = filepath.Join(fix.dir, "root")
	fix.write(t, "root/var/tmp/.keep", "")

	var read []string

	fix.sys.freeSpace = func(path string) (float64, error) {
		read = append(read, path)

		return 100 * gib, nil
	}

	// Without the variables of Portage, its defaults, which a new system has not created yet.
	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	want := []string{filepath.Join(fix.sys.root, "var", "tmp"), filepath.Join(fix.sys.root, "var")}
	if !slices.Equal(read, want) {
		t.Errorf("read %q, want %q", read, want)
	}
}

func TestPlanChecksSpaceOnlyOnMountedShares(t *testing.T) {
	t.Parallel()

	fix, read := spaceFixture(t, updateCommand, "", "")
	share := filepath.Join(fix.dir, "distfiles")
	fix.write(t, "mountinfo", rootTable)

	var out strings.Builder

	plan := develJob(t, fix, &out)
	plan.run.dryRun = true
	plan.mounted = []string{share}

	if status := plan.checkSpace(); status != 0 {
		t.Errorf("plan returned %d: %s", status, out.String())
	}

	assertContains(t, out.String(), share+" (DISTDIR): not mounted")

	if !slices.Equal(*read, []string{filepath.Join(fix.dir, "tmp", "portage")}) {
		t.Errorf("read %q before the mount", *read)
	}

	// Sermo also takes a reference to a share that another process already mounted.
	fix.write(t, "mountinfo", rootTable+"40 1 0:42 / "+share+" rw - nfs share rw\n")
	out.Reset()

	if status := plan.checkSpace(); status != refused {
		t.Errorf("plan returned %d on a full share: %s", status, out.String())
	}

	assertContains(t, out.String(), share+" (DISTDIR): 1.5 GiB")
}
