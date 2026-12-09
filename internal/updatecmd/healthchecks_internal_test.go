package updatecmd

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

const (
	pingURL   = "https://hc.example.com/ping/" + secret
	debugFlag = "--debug"
)

// pings are the requests that the fixture sent to the check of pingURL, as "PATH\nBODY".
func (f *fixture) pings() []string {
	var pings []string

	for _, sent := range f.slack.received() {
		rest, found := strings.CutPrefix(sent, pingURL)
		if found {
			pings = append(pings, rest)
		}
	}

	return pings
}

func TestTheCheckGetsTheStartAndTheEnd(t *testing.T) {
	t.Parallel()

	for _, status := range []int{0, 2} {
		fix := newFixture(t, "healthchecks:\n  update: "+pingURL+"\n  sync: https://hc.example.com/ping/other\n")
		fix.setenv("MOCK_EXIT", strconv.Itoa(status))

		got := fix.run(t, noSync, noSec, colorOff, quietFlag)
		assertStatus(t, got, status)

		want := []string{"/start\n", "/" + strconv.Itoa(status) + "\n" + fix.runFile(t, summaryTx)}
		if pings := fix.pings(); strings.Join(pings, "|") != strings.Join(want, "|") ||
			len(fix.slack.received()) != len(want) {
			t.Errorf("status %d: got %q, want %q", status, fix.slack.received(), want)
		}

		if notes := fix.runFile(t, "notifications.log"); notes != "Healthchecks start: sent\nHealthchecks: sent\n" {
			t.Errorf("notifications: %q", notes)
		}

		for _, log := range fix.runFiles(t, "*") {
			assertLacks(t, fix.read(t, strings.TrimPrefix(log, fix.dir+"/")), secret)
		}

		assertLacks(t, got.stdout+got.stderr, secret)
	}
}

func TestEachCommandReportsToItsOwnCheck(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "healthchecks:\n  update: https://hc.example.com/ping/update\n  sync: "+pingURL+"\n")
	fix.command = syncCommand

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	if pings := fix.pings(); len(pings) != 2 || len(fix.slack.received()) != 2 {
		t.Errorf("got %q", fix.slack.received())
	}

	fix = newFixture(t, "healthchecks:\n  update: "+pingURL+"\n")
	fix.command = syncCommand

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	if sent := fix.slack.received(); len(sent) != 0 {
		t.Errorf("a sync reported to the check of the updates: %q", sent)
	}
}

func TestRunsThatAreNotTheWatchedOneReportNothing(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{planFlag},
		{debugFlag},
		{pretendFlag},
		{fetchFlag},
		{"--no-healthchecks"},
		{"--packages-only", "app-misc/foo"},
		{rebuildFlag, rubyCategory},
	} {
		fix := newFixture(t, "healthchecks:\n  update: "+pingURL+"\n")
		rubyTree(t, fix)

		got := fix.run(t, append([]string{noSync, noSec, colorOff, quietFlag}, args...)...)
		assertStatus(t, got, 0)

		if sent := fix.slack.received(); len(sent) != 0 {
			t.Errorf("%v: got %q", args, sent)
		}
	}
}

func TestTheCommandLineNamesTheCheck(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "healthchecks:\n  update: https://hc.example.com/ping/configured\n")
	fix.setenv("GLUS_HEALTHCHECKS_UPDATE", "https://hc.example.com/ping/environment")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, "--healthchecks", pingURL), 0)

	if pings := fix.pings(); len(pings) != 2 || len(fix.slack.received()) != 2 {
		t.Errorf("got %q", fix.slack.received())
	}
}

func TestAnInvalidPingURLStopsTheRun(t *testing.T) {
	t.Parallel()

	for _, conf := range []string{
		"healthchecks:\n  update: " + pingURL + "?create=1\n",
		"healthchecks:\n  update: ftp://hc.example.com/" + secret + "\n",
		"healthchecks:\n  nope: " + pingURL + "\n",
		"healthchecks: " + pingURL + "\n",
	} {
		fix := newFixture(t, conf)

		got := fix.run(t, noSync, noSec, colorOff)
		assertStatus(t, got, 2)
		assertLacks(t, got.stdout+got.stderr, secret)

		if fix.exists("logs") || len(fix.slack.received()) != 0 {
			t.Errorf("%q: ran", conf)
		}
	}
}

func TestAFailedPingKeepsTheStatus(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "healthchecks:\n  update: "+pingURL+"\n")
	fix.slack.status = http.StatusNotFound

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 0)
	assertContains(t, got.stderr, "Healthchecks start notification failed: the Healthchecks server answered 404 "+
		"Not Found; update exit status is unchanged", "Healthchecks notification failed")
	assertLacks(t, got.stdout+got.stderr, secret)

	if notes := fix.runFile(t, "notifications.log"); notes != "Healthchecks start: failed\nHealthchecks: failed\n" {
		t.Errorf("notifications: %q", notes)
	}
}

func TestThePingURLsDoNotReachTheCommands(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "healthchecks:\n  update: "+pingURL+"\n  webapps: "+pingURL+"\n")
	fix.setenv("GLUS_HEALTHCHECKS_SYNC", pingURL)
	fix.behave(t, emergeFn, `env >>"$FAKES/environment"`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
	assertContains(t, fix.read(t, "environment"), "LC_ALL=C\n")
	assertLacks(t, fix.read(t, "environment"), secret)
}

func TestHealthchecksURL(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "healthchecks:\n  webapps: "+pingURL+"\n")

	got, err := HealthchecksURL(fix.dir+"/etc/portage", webappsCommand, []string{"GLUS_HEALTHCHECKS_WEBAPPS=x"},
		func(string) {})
	if err != nil || got != pingURL {
		t.Errorf("got %q, %v", got, err)
	}

	got, err = HealthchecksURL(fix.dir+"/none", webappsCommand, []string{"GLUS_HEALTHCHECKS_WEBAPPS=" + pingURL},
		func(string) {})
	if err != nil || got != pingURL {
		t.Errorf("from the environment: got %q, %v", got, err)
	}
}
