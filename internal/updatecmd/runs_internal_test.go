package updatecmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
)

// show runs glus status or glus logs, as show tells, in the fixture.
func (f *fixture) show(t *testing.T, show func(args, env []string, stdout, stderr io.Writer, sys *system) int,
	args ...string,
) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := show(args, f.env, &stdout, &stderr, f.sys)

	return outcome{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

// holdLock takes the fixture's lock as a run does, until the test ends.
func holdLock(t *testing.T, fix *fixture) {
	t.Helper()

	lock, err := os.OpenFile(filepath.Join(fix.dir, "lock"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		closeErr := lock.Close()
		if closeErr != nil {
			t.Error(closeErr)
		}
	})

	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		t.Fatal(err)
	}
}

// runningRun is a run that started then and has not ended: it finished a step, mounted the tree and runs a
// command of step 1.
func runningRun(t *testing.T, fix *fixture, started time.Time) string {
	t.Helper()

	name := "run-" + started.UTC().Format("20060102T150405Z") + "-running"
	dir := filepath.Join("logs", name)

	fix.write(t, filepath.Join(dir, marker), "")
	fix.write(t, filepath.Join(dir, summaryTx), "")
	fix.write(t, filepath.Join(dir, "steps.tsv"), "0\tcompleted\t0\t33\tSync portage\n")
	fix.write(t, filepath.Join(dir, "commands.tsv"), "0\tcommand-standalone-1.log\t0\tstandalone\t"+
		"sermoctl mount /usr/portage \tsermoctl\n0\tcommand-0-1.log\t33\t0\temaint -a sync \temaint\n")
	fix.write(t, filepath.Join(dir, "command-standalone-1.log.meta"),
		"Step: standalone\nCommand: sermoctl mount /usr/portage \nStatus: running\nExit: 0\nDuration: 0s\n")
	fix.write(t, filepath.Join(dir, "command-0-1.log.meta"),
		"Step: 0\nCommand: emaint -a sync \nStatus: running\nExit: 0\nDuration: 33s\n")
	fix.write(t, filepath.Join(dir, "command-1-1.log.meta"),
		"Step: 1\nCommand: emerge -uDN system \nStatus: running\n")
	fix.write(t, filepath.Join(dir, "command-1-1.log"), "Building\n")

	return name
}

func TestLogsListAndShowTheRuns(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	fix.command = syncCommand
	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	update, sync := filepath.Base(runDirs(t, fix, "run-")[0]), filepath.Base(runDirs(t, fix, "sync-")[0])

	got := fix.show(t, showLogs)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "STARTED  ", "  update  ", "  success  ", update, "  sync  ", sync)

	got = fix.show(t, showLogs, "last")
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "GLUS sync on ", "Command logs:\n  step 0: "+syncCall+" (exit 0, 0s) command-0-")

	// Step 4 of an update that does not sync updates Portage.
	got = fix.show(t, showLogs, updateCommand, "4")
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "==> "+filepath.Join(fix.dir, "logs", update, "command-4-"), "(exit 0, 0s)\n",
		"Fake emerge: ")
}

func TestLogsRefuseWhatNamesNothing(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")
	oldRun(t, fix, "run-20261201T210000Z-one", true, true, time.Hour)
	oldRun(t, fix, "run-20261202T210000Z-two", true, true, time.Hour)

	for _, test := range []struct {
		want string
		args []string
	}{
		{"no run matches nothing", []string{"nothing"}},
		{"several runs match 2026", []string{"2026"}},
		{"no run matches sync", []string{syncCommand}},
		{"the run has no command in step 7", []string{"20261201", "7"}},
		{"unexpected argument x", []string{"last", "0", "x"}},
	} {
		got := fix.show(t, showLogs, test.args...)
		assertStatus(t, got, cli.ExitUsage)
		assertContains(t, got.stderr, test.want)
	}
}

func TestLogsTreatTheLogDirectoryLiterally(t *testing.T) {
	t.Parallel()

	const (
		selected = "logs[1]"
		name     = "run-20261204T115200Z-sample"
		log      = "command-6-1.log"
	)

	fix := commandFixture(t, updateCommand, "")

	for _, dir := range []string{selected, "logs1"} {
		run := filepath.Join(dir, name)
		fix.write(t, filepath.Join(run, marker), "")
		fix.write(t, filepath.Join(run, log+metaSuffix), "Step: 6\nCommand: emerge -u world\nExit: 0\nDuration: 4s\n")
		fix.write(t, filepath.Join(run, log), dir+"\n")
	}

	dir := filepath.Join(fix.dir, selected)
	got := fix.show(t, showLogs, "--log-dir", dir, name, "6")

	want := "==> " + filepath.Join(dir, name, log) + ": emerge -u world (exit 0, 4s)\n" + selected + "\n"
	if got.status != cli.ExitOK || got.stderr != "" || got.stdout != want {
		t.Errorf("glus logs = %+v, want %q", got, want)
	}
}

func TestLogsReportUnreadableOutputAsIncomplete(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")
	name := runningRun(t, fix, time.Now())
	dir := filepath.Join("logs", name)
	missing := "command-1-2.log"
	fix.write(t, filepath.Join(dir, missing+".meta"), "Step: 1\nCommand: emerge -uDN world\nStatus: running\n")

	got := fix.show(t, showLogs, name, "1")
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "Building\n", "(unreadable: ")
	assertContains(t, got.stderr, "glus logs: ", filepath.Join(fix.dir, dir, missing))
}

func TestStatusTellsHowTheLastRunEnded(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")

	got := fix.show(t, showStatus)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "No glus run is in progress.\n")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	// A run that stopped without a summary is newer than the last one that ended.
	name := runningRun(t, fix, time.Now().Add(time.Minute))

	got = fix.show(t, showStatus)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "No glus run is in progress.\nUnfinished: "+filepath.Join(fix.dir, "logs", name),
		"\nLast run: update, success, started ")
	assertContains(t, fix.show(t, showLogs).stdout, "  unfinished  -     -         "+name)
}

func TestRunResultComesFromTheSummaryHeader(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	endedRun(t, fix, "run-20261204T150000Z-sample", "", failedUpdate+
		"Logs: /var/log/glus\nGLUS sync on host: success (exit 0)\nDuration: 1s\n")

	assertContains(t, fix.show(t, showStatus).stdout, "Last run: update, failed,", ", 3600s\n")
	assertContains(t, fix.doctor(t).stdout, "ended failed (exit 1)")

	got := fix.metrics(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, `glus_last_run_success{command="update"} 0`,
		`glus_last_run_duration_seconds{command="update"} 3600`)
	assertLacks(t, got.stdout, "glus_last_system_update_timestamp_seconds")
}

func TestAnUnreadableSummaryDoesNotMeanTheRunWasKilled(t *testing.T) {
	t.Parallel()

	const name = "run-20261204T150000Z-bad"

	fix, _ := doctorFixture(t, "")
	endedRun(t, fix, "run-20261203T150000Z-good", "", successfulUpdate)
	endedRun(t, fix, "sync-20261202T150000Z-done", "", "GLUS sync on host: success (exit 0)\n")

	dir := filepath.Join("logs", name)
	fix.write(t, filepath.Join(dir, marker), "")
	fix.write(t, filepath.Join(dir, "command-1-2.log.meta"), "Step: 1\nCommand: emaint sync\nExit: 0\nDuration: 2s\n")
	fix.write(t, filepath.Join(dir, "command-1-2.log"), "done\n")
	// A directory fails to read as a file even when the tests run as root.
	fix.write(t, filepath.Join(dir, summary, "other"), "")

	for _, got := range []outcome{fix.show(t, showStatus), fix.show(t, showLogs), fix.show(t, showLogs, name)} {
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stderr, filepath.Join(name, summary)) ||
			strings.Contains(got.stdout, "killed") || strings.Contains(got.stdout, stateUnfinished) {
			t.Errorf("unreadable summary: %+v", got)
		}
	}

	got := fix.show(t, showLogs, "good")
	if got.status != cli.ExitOK || got.stderr != "" || got.stdout != successfulUpdate {
		t.Errorf("unrelated summary: %+v", got)
	}

	got = fix.show(t, showLogs, name, "1")
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "emaint sync (exit 0, 2s)\ndone\n")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "\n  unknown    update: ", filepath.Join(name, summary))

	got = fix.metrics(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stderr, filepath.Join(name, summary))
	assertContains(t, got.stdout, `glus_last_run_success{command="sync"} 1`)
	assertLacks(t, got.stdout, `{command="update"}`, "glus_last_system_update_timestamp_seconds")
}

func TestStatusAndLogsTellARunThatPretended(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, pretendFlag), 0)

	assertContains(t, fix.show(t, showStatus).stdout, "\nLast run: update (partial), success, started ")
	assertContains(t, fix.show(t, showLogs).stdout, "  update (partial)  success  ")
}

func TestStatusFindsTheRunInProgressWithoutTakingTheLock(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")

	// Without a lock file, status creates none.
	assertStatus(t, fix.show(t, showStatus), 0)

	if fix.exists("lock") {
		t.Fatal("glus status created the lock")
	}

	name := runningRun(t, fix, time.Now().Add(-time.Minute))
	holdLock(t, fix)

	got := fix.show(t, showStatus)
	assertStatus(t, got, cli.ExitFound)
	assertContains(
		t,
		got.stdout,
		"A glus run is in progress: pid "+strconv.Itoa(os.Getpid())+", ",
		"\nCommand: update, started ",
		"\nLogs: "+filepath.Join(fix.dir, "logs", name)+"\n",
		"\n  0 completed: Sync portage (33s, exit 0)\n",
		"\nRunning: step 1, for ",
		": emerge -uDN system\n  Log: "+filepath.Join(fix.dir, "logs", name, "command-1-1.log"),
		"\nMounted by the run: /usr/portage\n",
	)
	assertContains(t, fix.show(t, showLogs).stdout, "  running  ")
	assertContains(t, fix.show(t, showLogs, "running", "1").stdout, "(running)\nBuilding\n")
}

// The run in progress has its summary, and sends its notifications: one that was killed long ago does not go on.
func TestStatusDoesNotTellAnOldRunAsTheOneInProgress(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand, "")
	killed := runningRun(t, fix, time.Now().Add(-48*time.Hour))
	ending := runningRun(t, fix, time.Now().Add(-time.Hour))
	fix.write(t, filepath.Join("logs", ending, summaryTx), "GLUS on web1: success (exit 0)\nDuration: 59m58s\n")
	holdLock(t, fix)

	got := fix.show(t, showStatus)
	assertStatus(t, got, cli.ExitFound)
	assertLacks(t, got.stdout, killed)
}

func TestALockThatOneReadLeavesOutIsFound(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path, locks, later := filepath.Join(dir, "lock"), filepath.Join(dir, "locks"), filepath.Join(dir, "later")

	err := os.WriteFile(path, nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	var info syscall.Stat_t

	err = syscall.Stat(path, &info)
	if err != nil {
		t.Fatal(err)
	}

	const others = "1: FLOCK  ADVISORY  WRITE 11 00:00:1 0 EOF\n"

	major, minor := deviceNumbers(info.Dev)
	held := fmt.Sprintf("%s2: FLOCK  ADVISORY  WRITE 4242 %02x:%02x:%d 0 EOF\n", others, major, minor, info.Ino)

	err = errors.Join(os.WriteFile(later, []byte(held), 0o600), syscall.Mkfifo(locks, 0o600))
	if err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}

	written := make(chan error, 1)

	go func() {
		// The open waits for the first read, which gets the pipe: the next one finds the file in its place.
		pipe, openErr := root.OpenFile("locks", os.O_WRONLY, 0)
		if openErr != nil {
			written <- openErr

			return
		}

		_, writeErr := pipe.WriteString(others)
		written <- errors.Join(os.Rename(later, locks), writeErr, pipe.Close())
	}()

	holder, err := lockHolder(locks, path)
	if holder != 4242 || err != nil {
		t.Errorf("holder = %d, %v; want 4242", holder, err)
	}

	err = errors.Join(<-written, root.Close())
	if err != nil {
		t.Fatal(err)
	}
}

func TestStatusNamesTheShellWhoseFlockTookTheLock(t *testing.T) {
	t.Parallel()

	_, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("no flock: ", err)
	}

	fix := commandFixture(t, updateCommand, "")
	runningRun(t, fix, time.Now().Add(-time.Minute))

	lock, err := os.OpenFile(filepath.Join(fix.dir, "lock"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		closeErr := lock.Close()
		if closeErr != nil {
			t.Error(closeErr)
		}
	})

	// As in glus.sh, flock takes the lock on a descriptor that it shares with this process, and ends.
	taker := exec.CommandContext(t.Context(), "flock", "-n", "3")
	taker.ExtraFiles = []*os.File{lock}

	err = taker.Run()
	if err != nil {
		t.Fatal(err)
	}

	got := fix.show(t, showStatus)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "A glus run is in progress: pid "+strconv.Itoa(os.Getpid())+", ")
}
