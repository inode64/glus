package updatecmd

import (
	"slices"
	"strings"
	"testing"
)

const webappsCall = glusFn + " webapps --no-healthchecks"

// before tells whether the first call that holds first comes before the first that holds then.
func before(calls []string, first, then string) bool {
	at := func(part string) int {
		return slices.IndexFunc(calls, func(call string) bool { return strings.Contains(call, part) })
	}

	return at(first) >= 0 && at(then) >= 0 && at(first) < at(then)
}

func TestTheUpdateBringsTheWebApplicationsUpToDateBeforeTheClean(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	assertStatus(t, fix.run(t, noSync, colorOff, quietFlag, "--clean"), 0)

	calls := fix.calls(t, emergeFn, glusFn)
	if !slices.Contains(calls, webappsCall) || !before(calls, "-u @security", webappsCall) ||
		!before(calls, webappsCall, "--depclean") {
		t.Errorf("calls %q", calls)
	}

	assertContains(t, fix.runFile(t, "steps.tsv"), "\tUpdate web applications\n")
}

func TestPretendingOnlyTellsWhatTheWebApplicationsNeed(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, pretendFlag), 0)

	if calls := fix.calls(t, glusFn); !slices.Equal(calls, []string{
		webappsCall + " --pretend", perlCall + " -p -- -v --fail-clean=y --ask=n --color n",
		revdepCall + " -p -- -v --fail-clean y --ask=n --color n -p", "glus world --check",
	}) {
		t.Errorf("calls %q", calls)
	}
}

func TestAWebApplicationThatNeedsAttentionDoesNotStopTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, glusFn, `[ "$1" != webapps ] || exit 1`)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 1)

	// The steps after it ran: the rebuilds and the check of the reverse dependencies.
	calls := fix.calls(t, glusFn, emergeFn)
	if !before(calls, webappsCall, "@preserved-rebuild") || !slices.ContainsFunc(calls,
		func(call string) bool { return strings.HasPrefix(call, revdepCall) }) {
		t.Errorf("calls %q", calls)
	}

	steps := fix.runFile(t, "steps.tsv")
	assertContains(t, steps, "\tfailed\t1\t", "\tUpdate web applications\n", "\tCheck systemd version\n")
	assertLacks(t, steps, "previous step failed")
	assertContains(t, fix.runFile(t, summaryTx), "failed")
}

func TestAFailureAfterTheWebApplicationsStillStopsTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, glusFn, `case $1 in webapps) exit 1 ;; revdep) exit 3 ;; esac`)

	// The step that stops the run gives its status.
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 3)
	assertContains(t, fix.runFile(t, "steps.tsv"), "previous step failed")
}

func TestAFailedUpdateStillConfiguresWhatItMerged(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `printf 'Fake emerge: %s\n' "$*"
case "$*" in "-v "*"-uDN world"*) exit 1 ;; esac`)

	// The build of world stops the run with its status, but glus webapps configures what it merged before it failed.
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, worldFlag, "--clean"), 1)

	calls := fix.calls(t, emergeFn, glusFn)
	if !before(calls, "-uDN world", webappsCall) || slices.ContainsFunc(calls, func(call string) bool {
		return strings.Contains(call, "@preserved-rebuild") || strings.Contains(call, "--depclean")
	}) {
		t.Errorf("calls %q", calls)
	}

	steps := fix.runFile(t, "steps.tsv")
	assertContains(t, steps, "Rebuild preserved packages (previous step failed)")

	webapps := slices.IndexFunc(strings.Split(steps, "\n"), func(line string) bool {
		return strings.HasSuffix(line, "\tUpdate web applications") && strings.Contains(line, "\tcompleted\t0\t")
	})
	if webapps < 0 {
		t.Errorf("steps.tsv without the completed update of the web applications:\n%s", steps)
	}
}

func TestWhichRunsUpdateTheWebApplications(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		command, conf string
		args          []string
		runs          bool
	}{
		{maintainCommand, "", nil, true},
		{updateCommand, "webapps: false\n", nil, false},
		{updateCommand, "", []string{"--no-webapps"}, false},
		{maintainCommand, "webapps: false\n", []string{"--webapps"}, true},
		{updateCommand, "", []string{fetchFlag}, false},
		{updateCommand, "", []string{"--packages-only", "app-misc/foo"}, false},
		{syncCommand, "", nil, false},
		{cleanCommand, "", nil, false},
	} {
		fix := newFixture(t, test.conf)
		fix.command = test.command

		args := []string{colorOff, quietFlag}
		if test.command == updateCommand {
			args = append(args, noSync, noSec)
		}

		assertStatus(t, fix.run(t, append(args, test.args...)...), 0)

		runs := slices.ContainsFunc(fix.calls(t, glusFn), func(call string) bool {
			return strings.HasPrefix(call, webappsCall)
		})
		if runs != test.runs {
			t.Errorf("%+v: ran %v", test, runs)
		}
	}
}
