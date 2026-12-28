package updatecmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

// buildingRun is a run whose command builds slowBuild, which took 90s the last time, for 30s, and has needsSlow and
// a binary package left. With skips, it can skip packages, and skips those. It returns the log of the command.
func buildingRun(t *testing.T, skips *string) (*fixture, string) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root sees every process, and that no build of the package runs")
	}

	fix, tree := doctorFixture(t, "")
	fix.command = updateCommand
	log := filepath.Join("logs", runningRun(t, fix, time.Now().Add(-time.Minute)), "command-1-1.log")

	fix.write(t, log, `[ebuild     U  ] dev-lang/slow-3.1:3::gentoo [3.0:3::gentoo] 0 KiB
[ebuild  N     ] app-misc/needs-1::gentoo 0 KiB
[binary  N     ] app-misc/ready-1-2::gentoo 0 KiB

>>> Emerging (1 of 3) dev-lang/slow-3.1::gentoo
`)

	now := time.Now()
	began := now.Add(-time.Minute)

	err := os.Chtimes(filepath.Join(fix.dir, log+metaSuffix), began, began)
	if err != nil {
		t.Fatal(err)
	}

	tree.File(emergeLog, merged("dev-lang/slow-3.0", now.Add(-24*time.Hour), 90)+
		fmt.Sprintf("%d:  >>> emerge (1 of 3) %s to /\n", now.Add(-30*time.Second).Unix(), slowBuild))
	holdLock(t, fix)

	if skips != nil {
		fix.write(t, log+skipSuffix, *skips)
	}

	return fix, log
}

func TestQueueTellsWhatIsLeftToBuild(t *testing.T) {
	t.Parallel()

	const (
		slowRow  = "build    [ebuild     U  ] dev-lang/slow-3.1  for 3"
		lastRow  = "\ninstall  [binary  N     ] app-misc/ready-1   time unknown\n"
		notHere  = "This build cannot skip packages"
		stillAll = "\nbuild    [ebuild  N     ] app-misc/needs-1   time unknown"
	)

	skips := needsSlow + "\n"
	fix, _ := buildingRun(t, &skips)
	got := fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, slowRow, "s left by ", "\nskip     [ebuild  N     ] app-misc/needs-1   time unknown",
		lastRow, "\nLeft to merge: about ", "s for 1 of 2 packages, merged one after another\n")
	assertLacks(t, got.stdout, notHere)

	// A run of an older glus, or a command that is not emerge, reads no file: a list would promise what it cannot do.
	fix, _ = buildingRun(t, nil)
	screens(t, fix)

	got = fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, slowRow, stillAll, lastRow, notHere)
}

// With --quiet in EMERGE_DEFAULT_OPTS, emerge lists nothing, and still tells what it builds.
func TestQueueTellsWhatAQuietBuildBuilds(t *testing.T) {
	t.Parallel()

	skips := ""
	fix, log := buildingRun(t, &skips)
	fix.write(t, log, ">>> Emerging (1 of 3) dev-lang/slow-3.1::gentoo\n")

	got := fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitOK)
	assertContains(
		t,
		got.stdout,
		"The build in progress lists no packages to skip, as with emerge --quiet:\n  Merge of "+slowBuild+" (1 of 3), for 3",
	)
}

// With --jobs, two slots of a package may build at once, as those of dev-lang/python.
func TestQueueTellsTwoSlotsThatBuildAtOnce(t *testing.T) {
	t.Parallel()

	skips := ""
	fix, log := buildingRun(t, &skips)
	fix.write(t, log, `[ebuild     U  ] dev-lang/slow-3.1:3::gentoo [3.0:3::gentoo] 0 KiB
[ebuild     U  ] dev-lang/slow-4.1:4::gentoo [4.0:4::gentoo] 0 KiB
>>> Emerging (1 of 2) dev-lang/slow-3.1::gentoo
>>> Emerging (2 of 2) dev-lang/slow-4.1::gentoo
`)

	err := os.WriteFile(filepath.Join(fix.sys.root, emergeLog), fmt.Appendf(nil,
		"%[1]d:  >>> emerge (1 of 2) dev-lang/slow-3.1 to /\n%[1]d:  >>> emerge (2 of 2) dev-lang/slow-4.1 to /\n",
		time.Now().Add(-20*time.Second).Unix()), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	got := fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, slowBuild+"  for 2", "dev-lang/slow-4.1  for 2")
}

func TestQueueTellsTheRunWhatToSkip(t *testing.T) {
	t.Parallel()

	// gone was skipped by an earlier build, and is not on the list of this one.
	const before = "app-misc/gone-1\n"

	for _, test := range []struct {
		skips, want, asks, tells string
		keys                     []string
	}{
		{
			skips: before, keys: []string{" ", "j", " ", "j", " ", "e", "y"},
			want: before + slowBuild + "\n" + needsSlow + "\n",
			asks: "Stop building " + slowBuild + ", skip 1 package? y/N",
			// The binary package under the cursor goes on.
			tells: "The run skips: app-misc/gone-1, " + slowBuild + ", " + needsSlow + "\n",
		},
		{
			skips: needsSlow + "\n", keys: []string{"j", " ", "e", "y"}, want: "",
			asks: "Build 1 skipped package after all? y/N", tells: "The run skips no package.\n",
		},
		{
			skips: before, keys: []string{"e", "y"}, want: before,
			asks: "Nothing changes. Close the list? y/N", tells: "The run skips: app-misc/gone-1\n",
		},
		{skips: before, keys: []string{" ", "e", "n", "q"}, want: before, asks: "Stop building", tells: ""},
	} {
		fix, log := buildingRun(t, &test.skips)
		consoles := screens(t, fix, test.keys)

		got := fix.show(t, showQueue)
		assertStatus(t, got, cli.ExitOK)
		assertContains(t, consoles[0].Screen.String(), test.asks, "Space x: skip/build  e: tell the run  q: quit")

		if skips := fix.read(t, log+skipSuffix); skips != test.want || got.stdout != test.tells {
			t.Errorf("%q: skips %q, told %q; want %q, %q", test.keys, skips, got.stdout, test.want, test.tells)
		}
	}
}

func TestQueueTellsThatTheBuildEnded(t *testing.T) {
	t.Parallel()

	skips := ""
	fix, log := buildingRun(t, &skips)
	consoles := screens(t, fix, []string{" ", "e", "y"})
	open := fix.sys.show
	fix.sys.show = func(list tui.Model) error {
		fix.write(t, log+metaSuffix, "Step: 1\nCommand: emerge -uDN system \nStatus: running\nExit: 0\nDuration: 9s\n")

		return open(list)
	}

	got := fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stderr, "the build ended meanwhile: nothing was skipped")
	assertContains(t, consoles[0].Screen.String(), slowBuild)

	if left := fix.read(t, log+skipSuffix); left != "" {
		t.Errorf("skips %q", left)
	}
}

func TestQueueWithoutABuild(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	fix.command = updateCommand

	got := fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitOK)

	if got.stdout != "No glus run is in progress.\n" {
		t.Errorf("without a run: %q", got.stdout)
	}

	assertStatus(t, fix.show(t, showQueue, "world"), cli.ExitUsage)

	// The command of the run lists nothing to merge.
	runningRun(t, fix, time.Now().Add(-time.Minute))
	holdLock(t, fix)
	tree.File(emergeLog, "")

	got = fix.show(t, showQueue)
	assertStatus(t, got, cli.ExitOK)

	if got.stdout != "The run in progress builds nothing now.\n" {
		t.Errorf("without a build: %q", got.stdout)
	}
}
