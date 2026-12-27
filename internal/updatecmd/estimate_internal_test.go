package updatecmd

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	emergeLog = "/var/log/emerge.log"
	worldFile = "/var/lib/portage/world"
)

// merged is what the emerge log keeps of a merge of cpv that began at started and took seconds.
func merged(cpv string, started time.Time, seconds int64) string {
	return fmt.Sprintf("%d:  >>> emerge (1 of 1) %s to /\n%d:  ::: completed emerge (1 of 1) %s to /\n",
		started.Unix(), cpv, started.Unix()+seconds, cpv)
}

func TestPlanEstimatesHowLongUpdatingWorldTakes(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(worldFile, "app-misc/kept\n")

	plan := func() string {
		got := fix.run(t, planFlag, colorOff, noSec, worldFlag, "--exclude=app-misc/skipped")
		assertStatus(t, got, 0)

		return got.stdout
	}

	assertContains(t, plan(), "] Duration not estimated: read the log: ")

	long := time.Now().Add(-24 * time.Hour)
	tree.File(emergeLog, merged("app-misc/kept-1", long, 30))
	assertContains(t, plan(), "-uDN world --complete-graph=y --with-bdeps=y \n",
		"] Estimated duration: nothing to merge, by the tree as it is now\n")

	// kept has a newer version, other one that never merged, and skipped is excluded.
	for _, name := range []string{"kept", "other", "skipped"} {
		tree.Ebuild(portagetest.Main, "app-misc/"+name+"-2", keywordsStable)
	}

	tree.Installed("app-misc/other-1", "0", nil)
	tree.Installed("app-misc/skipped-1", "0", nil)
	tree.File(worldFile, "app-misc/kept\napp-misc/other\napp-misc/skipped\n")
	assertContains(t, plan(),
		"] Estimated duration: about 30s for 1 of 2 packages, merged one after another, by the tree as it is now\n")

	// A run tells nothing, as emerge lists what it merges, and neither does the plan of one that only downloads.
	for _, args := range [][]string{{noSync}, {planFlag, fetchFlag}} {
		got := fix.run(t, append(args, colorOff, noSec, worldFlag)...)
		assertStatus(t, got, 0)
		assertLacks(t, got.stdout, "duration")
	}
}

func TestPlanDoesNotEstimateBelowATreeThatTheRunMounts(t *testing.T) {
	t.Parallel()

	fix := sharedTree(t, "", nfsTree())
	got := fix.run(t, planFlag, colorOff, noSec, worldFlag)

	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "] Duration not estimated: the run mounts "+portageTree+" first\n")
}

// A share without a repository, or one that others hold mounted, leaves the tree of the estimate as it is.
func TestPlanEstimatesWithTheTreeInPlace(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(emergeLog, merged("app-misc/kept-1", time.Now().Add(-24*time.Hour), 30))
	tree.File(worldFile, "app-misc/kept\n")
	tree.Ebuild(portagetest.Main, "app-misc/kept-2", keywordsStable)

	fix.fake(t, sermoctlFn)
	fix.behave(t, sermoctlFn, "printf 'mounted: true\\nrefcount: 1\\n'")

	for _, test := range []struct{ shared, mounted, want string }{
		{"/var/cache/distfiles", "32", "] Estimated duration: about 30s for 1 package"},
		{portagetest.MainLocation, "32", "] Duration not estimated: the run mounts " + portagetest.MainLocation + " first"},
		{portagetest.MainLocation, "0", "] Estimated duration: about 30s for 1 package"},
	} {
		fix.shares(t, test.shared)

		table := rootTable
		if test.mounted == "0" {
			table += "40 1 0:42 / " + test.shared + " rw - nfs share rw\n"
		}

		fix.write(t, "mountinfo", table)

		got := fix.run(t, planFlag, colorOff, noSec, worldFlag)
		assertStatus(t, got, 0)
		assertContains(t, got.stdout, test.want)
	}
}

func TestStatusTellsWhatIsLeftToMerge(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	fix.command = updateCommand

	name := runningRun(t, fix, time.Now().Add(-time.Minute))
	fix.write(t, filepath.Join("logs", name, "command-1-1.log"), `These are the packages that would be merged, in order:

[ebuild     U  ] app-misc/kept-2::gentoo [1::gentoo]
[ebuild     U  ] app-misc/other-2::gentoo [1::gentoo]
[ebuild     U  ] app-misc/slow-2::gentoo [1::gentoo]
[ebuild  N     ] app-misc/new-1::gentoo

>>> Emerging (1 of 4) app-misc/kept-2::gentoo
`)
	holdLock(t, fix)

	// The command merged kept, and other failed or runs: slow, which took 30s the last time, and new are left.
	now := time.Now()
	tree.File(emergeLog, merged("app-misc/slow-1", now.Add(-24*time.Hour), 30)+
		merged("app-misc/kept-2", now, 0)+
		fmt.Sprintf("%d:  >>> emerge (2 of 4) app-misc/other-2 to /\n", now.Unix()))

	got := fix.show(t, showStatus)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\nRunning: step 1, for ",
		"\n  Still to merge: about 30s for 1 of 2 packages, merged one after another\n")
	assertLacks(t, got.stdout, "kept-2")

	// Debian has no emerge log.
	debian := newDebianFixture(t, "")
	runningRun(t, debian, time.Now().Add(-time.Minute))
	holdLock(t, debian)

	got = debian.show(t, showStatus)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\nRunning: step 1, for ")
	assertLacks(t, got.stdout, "Still to merge")
}

// The log of merges of this system tells nothing of those of a client.
func TestStatusLeavesOutTheMergesOfAClient(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	fix.command = updateCommand
	dir := filepath.Join("logs", runningRun(t, fix, time.Now().Add(-time.Minute)))
	fix.write(t, filepath.Join(dir, "command-1-1.log.meta"),
		"Step: 1\nCommand: "+sshPrefix+"client emerge -uKDN world \nStatus: running\n")
	fix.write(t, filepath.Join(dir, "command-1-1.log"), "[binary     U  ] app-misc/slow-2::gentoo [1::gentoo]\n")
	holdLock(t, fix)

	got := fix.show(t, showStatus)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "client emerge -uKDN world")
	assertLacks(t, got.stdout, "Still to merge")
}
