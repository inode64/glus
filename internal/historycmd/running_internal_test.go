package historycmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

// The actions that run, as the text tells them at 1h48m20s after gcc began.
const (
	runningGCC = "Tue Nov 21 20:53:30 2023 (1/3) 6500 sys-devel/gcc - -> 14.1.0-r2 (running), about 11m40s left by the " +
		"longest of its last 3 merges of 14.1.0\n"
	runningGo = "Tue Nov 21 20:53:40 2023 (2/3) 6490 dev-lang/go - -> 1.25.2 (running), 1h47m49s past the " +
		"longest of its last 2 merges of older versions\n"
	runningOld = "Tue Nov 21 20:53:50 2023 (-/-) 6480 app-misc/old 1 -> delete (running), how long is left is " +
		"unknown: no unmerge of it to go by\n"
)

func TestRunning(t *testing.T) {
	t.Parallel()

	dir := buildsTree(t)
	proc := fakeProc(t)
	// Without root, a sandbox shows gcc building, but not the build log that the merge of go writes, nor the log of
	// the unmerge of old.
	sandbox := t.TempDir()

	err := os.MkdirAll(filepath.Join(sandbox, "100"), 0o750)
	if err == nil {
		err = os.WriteFile(filepath.Join(sandbox, "100", "cmdline"), []byte("[sys-devel/gcc-14.1.0-r2] sandbox\x00"),
			0o600)
	}

	if err != nil {
		t.Fatal(err)
	}

	const logAlone = "glus history: only root sees the builds of every user in /proc: what runs comes from the " +
		"log alone\n"

	for _, test := range []struct {
		sys            host
		stdout, stderr string
		args           []string
		status         int
	}{
		{sys: builds(t, "", proc, true), stdout: runningGCC + runningGo + runningOld, stderr: "", args: nil, status: 0},
		{
			sys: builds(t, "", proc, false), stdout: runningGCC + runningGo + runningOld, stderr: logAlone, args: nil,
			status: 0,
		},
		{
			sys: builds(t, "", sandbox, false), stdout: runningGCC + runningGo + runningOld, stderr: logAlone, args: nil,
			status: 0,
		},
		// As root, proc shows nothing building: the log lists the builds of the runs that were killed.
		{
			sys: builds(t, "", t.TempDir(), true), stdout: "", stderr: "glus history: nothing is merging\n", args: nil,
			status: 0,
		},
		{
			sys: builds(t, "", t.TempDir(), false), stdout: runningGCC + runningGo + runningOld, stderr: logAlone, args: nil,
			status: 0,
		},
		{
			sys: builds(t, "", proc, true), args: []string{"gcc", "app-misc/stale"}, stdout: runningGCC,
			stderr: "glus history: app-misc/stale is not merging\n", status: cli.ExitFound,
		},
	} {
		status, stdout, stderr := runOn(t, test.sys, append([]string{rootFlag, dir, runningFlag}, test.args...)...)
		if status != test.status || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("history --running %q with proc %s = %d, stdout\n%s\nstderr %q", test.args, test.sys.proc, status,
				stdout, stderr)
		}
	}
}

func TestRunningSinceBoot(t *testing.T) {
	t.Parallel()

	// The system booted after gcc and go began: they are not running, whatever the log tells.
	proc := t.TempDir()

	err := os.WriteFile(filepath.Join(proc, "stat"), []byte("btime 1700600025\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, _ := runOn(t, builds(t, "", proc, false), rootFlag, buildsTree(t), runningFlag)
	if status != cli.ExitOK || stdout != runningOld {
		t.Fatalf("history --running after a boot = %d, stdout %q", status, stdout)
	}
}

func TestRunningForgetsTheRunsThatTheBootEnded(t *testing.T) {
	t.Parallel()

	// The system went down in a run, which never logged its end; after the boot, a build failed in a run that
	// ended.
	tree := portagetest.New(t)
	tree.File(logFile, "1700000000:  *** emerge --update world\n"+
		"1700000010:  >>> emerge (1 of 1) app-misc/killed-1 to /\n"+
		"1700500000:  *** emerge --oneshot app-misc/foo\n"+
		"1700500010:  >>> emerge (1 of 1) app-misc/foo-2 to /\n"+
		"1700500020:  *** exiting unsuccessfully with status '1'.\n"+
		"1700500020:  *** terminating.\n")

	proc := t.TempDir()

	err := os.WriteFile(filepath.Join(proc, "stat"), []byte("btime 1700400000\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, _ := runOn(t, builds(t, "", proc, false), rootFlag, tree.Dir, runningFlag)
	if status != cli.ExitOK || stdout != "" {
		t.Fatalf("history --running after a run that the boot ended = %d, stdout %q", status, stdout)
	}
}

func TestRunningTellsAMergeWithTheUnmergeOfTheVersionItReplaces(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(logFile, "1700000000:  *** emerge --update app-misc/foo\n"+
		"1700000010:  >>> emerge (1 of 1) app-misc/foo-2 to /\n"+
		"1700003010:  >>> AUTOCLEAN: app-misc/foo:0\n"+
		"1700003010:  === Unmerging... (app-misc/foo-1)\n")

	sys := host{
		now:        time.Unix(1700003100, 0).UTC(),
		stdin:      strings.NewReader(""),
		proc:       t.TempDir(),
		privileged: false,
	}

	_, stdout, _ := runOn(t, sys, rootFlag, tree.Dir, runningFlag, "--autoclean")
	if !strings.HasPrefix(stdout, "Tue Nov 14 22:13:30 2023 (1/1) 3090 app-misc/foo - -> 2 (running), ") ||
		!strings.Contains(stdout, "\nTue Nov 14 23:03:30 2023 (-/-) 90 app-misc/foo 1 -> delete (running), ") {
		t.Fatalf("history --running --autoclean = stdout %q", stdout)
	}
}

// With --jobs, two slots of a package build at once, and only the last that began was told. The log also keeps a merge
// of a run that was killed, which no process shows.
func TestRunningTellsTwoSlotsThatBuildAtOnce(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(logFile, "1700000000:  *** emerge --update world\n"+
		"1700000010:  >>> emerge (1 of 1) dev-lang/python-3.12.1 to /\n"+
		"1700001000:  *** emerge --jobs=2 --update world\n"+
		"1700001010:  >>> emerge (1 of 2) dev-lang/python-3.13.2 to /\n"+
		"1700001020:  >>> emerge (2 of 2) dev-lang/python-3.14.1 to /\n")

	proc := t.TempDir()

	for pid, version := range map[string]string{"100": "3.13.2", "200": "3.14.1"} {
		err := os.Mkdir(filepath.Join(proc, pid), 0o750)
		if err == nil {
			err = os.WriteFile(filepath.Join(proc, pid, "cmdline"),
				[]byte("[dev-lang/python-"+version+"] sandbox\x00"), 0o600)
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	sys := host{now: time.Unix(1700001100, 0).UTC(), stdin: strings.NewReader(""), proc: proc, privileged: true}

	const want = "Tue Nov 14 22:30:10 2023 (1/2) 90 dev-lang/python - -> 3.13.2 (running), how long is left is " +
		"unknown: no merge of it to go by\n" +
		"Tue Nov 14 22:30:20 2023 (2/2) 80 dev-lang/python - -> 3.14.1 (running), how long is left is " +
		"unknown: no merge of it to go by\n"

	status, stdout, _ := runOn(t, sys, rootFlag, tree.Dir, runningFlag)
	if status != cli.ExitOK || stdout != want {
		t.Fatalf("history --running of two slots = %d, stdout\n%s\nwant\n%s", status, stdout, want)
	}
}

func TestRunningAsJSON(t *testing.T) {
	t.Parallel()

	status, stdout, stderr := runOn(t, builds(t, "", fakeProc(t), true), rootFlag, buildsTree(t), runningFlag,
		jsonFlag, "gcc")

	var got map[string][]runningReport

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitOK || err != nil || stderr != "" || len(got["running"]) != 1 {
		t.Fatalf("history --running --json = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	report := got["running"][0]
	if report.Expected == nil || *report.Expected != 7200 || report.Seconds != 6500 || report.Binary ||
		report.Package != "sys-devel/gcc-14.1.0-r2" || report.Action != "merge" {
		t.Fatalf("history --running --json = %+v", report)
	}

	_, stdout, stderr = runOn(t, builds(t, "", t.TempDir(), true), rootFlag, buildsTree(t), runningFlag, jsonFlag)
	if stdout != `{"running":[]}`+"\n" || stderr != "" {
		t.Fatalf("history --running --json of nothing = stdout %q, stderr %q", stdout, stderr)
	}
}

func TestLogBuild(t *testing.T) {
	t.Parallel()

	const oldBuild = "app-misc/old-1"

	for target, want := range map[string]string{
		"/var/tmp/portage/dev-lang/go-1.25.2/temp/build.log":        "dev-lang/go-1.25.2",
		"/home/tmp/portage/dev-lang/go-1.25.2/temp/build.log.zst":   "dev-lang/go-1.25.2",
		"/var/log/portage/app-misc:old-1:20231121-211350.log":       oldBuild,
		"/var/log/portage/app-misc:old-1:20231121-211350.log.gz":    oldBuild,
		"/var/log/portage/elog/app-misc:old-1:20231121-211350.elog": "",
		"/var/log/portage/summary.log":                              "",
		// With FEATURES=split-log.
		"/var/log/portage/build/app-misc/old-1:20231121-211350.log":    oldBuild,
		"/var/log/portage/build/app-misc/old-1:20231121-211350.log.xz": oldBuild,
		"/var/log/portage/other/app-misc/old-1:20231121-211350.log":    "",
		"socket:[12345]": "",
	} {
		if got := logBuild(target); got != want {
			t.Errorf("logBuild(%q) = %q; want %q", target, got, want)
		}
	}
}

func TestCurrentAliases(t *testing.T) {
	t.Parallel()

	dir, proc := buildsTree(t), fakeProc(t)
	timed := strings.Replace(runningGCC, " 6500 ", " 1h48m20s ", 1)

	for flag, want := range map[string]string{"-c": runningGCC, "-ct": timed, "-tc": timed} {
		status, stdout, stderr := runOn(t, builds(t, "", proc, true), rootFlag, dir, flag, "gcc")
		if status != cli.ExitOK || stdout != want || stderr != "" {
			t.Errorf("history %s = %d, stdout %q, stderr %q; want %q", flag, status, stdout, stderr, want)
		}
	}
}
