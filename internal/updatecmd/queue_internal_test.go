package updatecmd

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
)

const (
	interactiveFlag = "-i"
	// queueCall is how glus asks emerge what it would merge.
	queueCall = "emerge -p -v -1 --quiet=n --ask=n --color n "
	// pretends is an emerge that lists three packages without those excluded, refuses to go without needed, and merges
	// whatever else it is asked.
	pretends = `case " $* " in *" -p "*) ;; *) exit 0 ;; esac
case "$*" in *--exclude=dev-libs/needed:0*)
	echo '!!! All ebuilds that could satisfy "dev-libs/needed" have been masked.'
	exit 1 ;;
esac
echo '[ebuild     U  ] dev-libs/needed-2::gentoo [1::gentoo] 0 KiB'
case "$*" in *--exclude=dev-lang/slow:3*) ;; *) echo '[ebuild  NS    ] dev-lang/slow-3.1:3/3.1::gentoo 0 KiB' ;; esac
case "$*" in *--exclude=app-misc/new:0*) ;; *) echo '[ebuild  N     ] app-misc/new-1::gentoo 0 KiB' ;; esac`
)

// screens gives fix a terminal for each of the lists that a run shows, with the keys pressed on each, which it draws
// one by one.
func screens(t *testing.T, fix *fixture, keys ...[]string) []*tuitest.Console {
	t.Helper()

	consoles := make([]*tuitest.Console, 0, len(keys))
	for _, pressed := range keys {
		consoles = append(consoles, tuitest.New(12, 140, pressed...))
	}

	shown := 0
	fix.sys.show = screen(t.Context(), func() (tui.Console, error) {
		if shown == len(consoles) {
			t.Errorf("the run shows more than %d lists", shown)

			return nil, tui.ErrNoTerminal
		}

		shown++

		return consoles[shown-1], nil
	})

	t.Cleanup(func() {
		if shown != len(consoles) {
			t.Errorf("the run showed %d lists, want %d", shown, len(consoles))
		}
	})

	return consoles
}

func TestInteractiveLeavesOutWhatTheListLeavesOut(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(emergeLog, merged("dev-lang/slow-3.0", time.Now().Add(-24*time.Hour), 90))
	fix.behave(t, emergeFn, pretends)

	// The second list, without slow, is accepted as it is.
	consoles := screens(t, fix, []string{"j", " ", "e"}, []string{"e"})
	got := fix.run(t, colorOff, packagesOnlyFlag, "app-misc/new", interactiveFlag)
	assertStatus(t, got, 0)

	const excluded = "--exclude=dev-lang/slow:3 "

	want := []string{
		queueCall + "-u -- app-misc/new",
		queueCall + excluded + "-u -- app-misc/new",
		"emerge -f -1 --keep-going --fail-clean y --ask=n --color n " + excluded + "-u -- app-misc/new",
		"emerge -v -1 --keep-going --fail-clean y --ask=n --color n " + excluded + "-u -- app-misc/new",
	}
	if calls := fix.calls(t, emergeFn); !slices.Equal(calls, want) {
		t.Errorf("calls %q\nwant  %q", calls, want)
	}

	assertContains(t, consoles[0].Screen.String(),
		"glus update  about 1m30s for 1 of 3 packages, merged one after another",
		"build     [ebuild     U  ] dev-libs/needed-2  time unknown",
		"build     [ebuild  NS    ] dev-lang/slow-3.1  about 1m30s",
		"excluded  [ebuild  NS    ] dev-lang/slow-3.1  about 1m30s",
		"glus update  unknown: 2 packages have no merge to go by")
	assertLacks(t, consoles[1].Screen.String(), "slow")
}

func TestInteractiveChoosesAgainWhenEmergeNeedsWhatWasLeftOut(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, pretends)

	consoles := screens(t, fix, []string{" ", "e"}, []string{"e"})
	got := fix.run(t, colorOff, packagesOnlyFlag, "app-misc/new", interactiveFlag)
	assertStatus(t, got, 0)

	assertContains(t, consoles[1].Screen.String(), "build     [ebuild     U  ] dev-libs/needed-2",
		`choose again: All ebuilds that could satisfy "dev-libs/needed" have been masked.`)

	// Asked for the build, without and with what was left out, and for the build again; then fetched and built.
	calls := fix.calls(t, emergeFn)
	if len(calls) != 5 {
		t.Fatalf("calls %q", calls)
	}

	assertLacks(t, calls[4], "--exclude")
}

func TestInteractiveBuildsNothingWithoutE(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, pretends)
	screens(t, fix, []string{"q"})

	// Nor does it fall back to the basic update of the system, as after a build that failed.
	got := fix.run(t, colorOff, noSync, "--system", interactiveFlag)
	assertStatus(t, got, interruptStatus)
	assertContains(t, got.stderr, "[ERROR] The list was closed without e: nothing is built\n")
	assertContains(t, got.stdout, ": interrupted (exit 130)\n")

	if calls := fix.calls(t, emergeFn); len(calls) != 1 || !strings.HasPrefix(calls[0], queueCall) {
		t.Errorf("calls %q", calls)
	}
}

func TestInteractiveShowsNoListWithNothingToBuild(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	screens(t, fix)

	got := fix.run(t, colorOff, packagesOnlyFlag, "app-misc/new", interactiveFlag)
	assertStatus(t, got, 0)

	// A plan shows the commands, and no list either.
	assertStatus(t, fix.run(t, colorOff, planFlag, packagesOnlyFlag, "app-misc/new", interactiveFlag), 0)
}

// emerge paints its list also for a pipe with --color=y, which EMERGE_DEFAULT_OPTS may hold.
func TestInteractiveReadsAListWithColors(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `case " $* " in *" -p "*) ;; *) exit 0 ;; esac
printf '[\033[32;01mebuild\033[39;49;00m     \033[36;01mU\033[0m  ] \033[32;01mdev-libs/needed-2::gentoo\033[0m\n'`)
	consoles := screens(t, fix, []string{"q"})

	assertStatus(t, fix.run(t, "--color=true", packagesOnlyFlag, "app-misc/new", interactiveFlag), interruptStatus)
	assertContains(t, consoles[0].Screen.String(), "build     [ebuild     U  ] dev-libs/needed-2")
}

// With --columns in EMERGE_DEFAULT_OPTS, emerge puts the version in a column of its own.
func TestInteractiveBuildsNothingThatItCannotShow(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `case " $* " in *" -p "*) ;; *) exit 0 ;; esac
echo '[ebuild     U  ] dev-libs/needed                         [2::gentoo]       [1::gentoo] 0 KiB'
echo 'Total: 1 package (1 upgrade), Size of downloads: 0 KiB'`)
	screens(t, fix)

	got := fix.run(t, colorOff, packagesOnlyFlag, "app-misc/new", interactiveFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "[ERROR] Unable to tell what emerge would merge: emerge lists them in another form, "+
		"such as that of --columns: 0 of 1 can be read\n")

	if calls := fix.calls(t, emergeFn); len(calls) != 1 {
		t.Errorf("calls %q", calls)
	}
}

func TestInteractiveStopsWithTheRefusalOfEmerge(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `echo 'emerge: there are no ebuilds to satisfy "app-misc/gone".'; exit 1`)
	screens(t, fix)

	got := fix.run(t, colorOff, packagesOnlyFlag, "app-misc/gone", interactiveFlag)
	assertStatus(t, got, 1)
	assertContains(t, got.stdout, "  emerge: no ebuild\n")

	if calls := fix.calls(t, emergeFn); len(calls) != 1 {
		t.Errorf("calls %q", calls)
	}
}

func TestInteractiveNeedsATerminal(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	got := fix.run(t, colorOff, packagesOnlyFlag, "app-misc/new", interactiveFlag)
	assertStatus(t, got, 2)

	if got.stderr != "[ERROR] -i needs a terminal: nothing is built\n" || fix.exists("calls") {
		t.Errorf("stderr %q, calls %q", got.stderr, fix.read(t, "calls"))
	}
}
