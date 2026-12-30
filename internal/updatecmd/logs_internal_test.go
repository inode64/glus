package updatecmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/internal/cli"
)

func TestRunKeepsLogsAndASummary(t *testing.T) {
	t.Parallel()

	for _, status := range []int{0, 2} {
		fix := newFixture(t, "")
		fix.setenv("MOCK_EXIT", strconv.Itoa(status))

		got := fix.run(t, noSync, noSec, colorOff, quietFlag)
		assertStatus(t, got, status)
		checkRunLogs(t, fix)

		summary := fix.runFile(t, summaryTx)
		assertContains(t, summary, fmt.Sprintf("exit %d)", status), "skipped:", "\nLogs: ")

		if got.stdout != summary {
			t.Errorf("a quiet run shows the summary alone:\n%s", got.stdout)
		}

		// The steps after the failure are skipped: the failure is counted once.
		if status != 0 {
			assertContains(t, summary, "failed (exit 2)", "; failed/interrupted: 1; ",
				"\n  skipped: Rebuild preserved packages (previous step failed) (0s, exit 0)\n")
		}
	}
}

// A full disk takes no new files, as a directory that cannot be written.
func TestARunThatCannotCreateFilesAnyMoreKeepsItsSummary(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `chmod 500 "$FAKES"/logs/run-*; exit 1`)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 1)

	info, err := os.Stat(fix.dir)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Chmod(filepath.Join(fix.dir, fix.runDir(t)), info.Mode())
	if err != nil {
		t.Fatal(err)
	}

	assertLacks(t, got.stderr, "Unable to write the summary")
	assertContains(t, fix.runFile(t, summaryTx), ": failed (exit 1)\n", "\n  failed: Update portage (")
	assertContains(t, fix.show(t, showStatus).stdout, "\nLast run: update, failed, started ")
}

func TestTheSummaryHasItsRoomOnTheDiskFromTheStart(t *testing.T) {
	t.Parallel()

	name := filepath.Join(t.TempDir(), summary)

	err := reserve(name, summarySpace)
	if err != nil {
		t.Fatal(err)
	}

	var stat unix.Stat_t

	err = unix.Stat(name, &stat)
	if err != nil {
		t.Fatal(err)
	}

	// Blocks counts units of 512 bytes; a file system without fallocate gives none.
	if stat.Size != 0 || stat.Blocks != 0 && stat.Blocks*512 < summarySpace {
		t.Errorf("size %d, blocks %d", stat.Size, stat.Blocks)
	}
}

// checkRunLogs checks the logs of a run: a private directory, a log and its description for each command, and
// each step recorded once.
func checkRunLogs(t *testing.T, fix *fixture) {
	t.Helper()

	info, err := os.Stat(filepath.Join(fix.dir, fix.runDir(t)))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("run directory: %v, %v", info, err)
	}

	logs := fix.runFiles(t, "command-*.log")
	if len(logs) < 2 {
		t.Fatalf("command logs %v", logs)
	}

	for _, log := range logs {
		if !fix.exists(strings.TrimPrefix(log, fix.dir+"/") + ".meta") {
			t.Errorf("no description of %s", log)
		}
	}

	seen := map[string]bool{}

	for line := range strings.Lines(fix.runFile(t, "steps.tsv")) {
		index, _, _ := strings.Cut(line, "\t")
		if seen[index] {
			t.Errorf("step %s recorded twice", index)
		}

		seen[index] = true
	}
}

func TestModesThatChangeNothingKeepNoLogs(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{planFlag, "--debug", pretendFlag, ""} {
		fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: always\n")
		args := []string{noSync, noSec, colorOff}

		if mode != "" {
			args = append(args, mode)
		}

		got := fix.run(t, args...)
		assertStatus(t, got, 0)
		assertLacks(t, got.stdout+got.stderr, secret)

		changes := mode == pretendFlag || mode == ""
		if fix.exists("logs") != changes || fix.exists("lock") != changes {
			t.Errorf("%q: logs %v, lock %v", mode, fix.exists("logs"), fix.exists("lock"))
		}

		if sent := fix.slack.received(); len(sent) != counted(mode == "", 1) {
			t.Errorf("%q: Slack got %q", mode, sent)
		}
	}
}

func TestWithoutColorNoEscapeReachesTheOutputOrTheLogs(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{no, auto} {
		fix := newFixture(t, "")
		fix.behave(t, "emaint", `if [ "$NOCOLOR" = true ] && [ "$NO_COLOR" = 1 ]; then echo plain output
else printf '\033[32mcolored output\033[0m\n'; fi`)

		got := fix.run(t, "--sync", noSec, "--color", mode)
		assertStatus(t, got, 0)
		assertContains(t, got.stdout, "plain output")
		assertLacks(t, got.stdout+got.stderr, "\x1b")

		for _, log := range fix.runFiles(t, "*") {
			assertLacks(t, fix.read(t, strings.TrimPrefix(log, fix.dir+"/")), "\x1b")
		}
	}
}

func TestTheSummaryShowsTheProblemsInColorOnTheTerminalAlone(t *testing.T) {
	t.Parallel()

	const (
		red, green, yellow = "\x1b[1;31m", "\x1b[1;32m", "\x1b[1;33m"
		reset              = "\x1b[0m"
	)

	run := func(status int) (string, string) {
		fix := killedFixture(t, "", compilerKilled(t)+otherKilled(t), 2, status)
		got := fix.run(t, packagesOnlyFlag, "app-misc/heavy app-misc/light", noSec, "--color=true", quietFlag)
		assertStatus(t, got, status)

		plain := fix.runFile(t, summaryTx)
		assertLacks(t, plain, "\x1b")

		// The colors are all the difference.
		if shown := cli.Uncolored(got.stdout); !strings.HasSuffix(shown, plain) {
			t.Errorf("shown %q, and the file has %q", shown, plain)
		}

		return got.stdout, plain
	}

	shown, plain := run(1)
	headline, _, _ := strings.Cut(plain, "\n")

	assertContains(t, shown, red+headline+reset+"\n")
	assertContains(t, shown, "; "+red+"failed/interrupted: 1"+reset+"; ")
	assertContains(t, shown, "\n  "+red+"failed: ")
	assertContains(t, shown, "exit 1"+reset+"\n")
	assertContains(t, shown, "\n"+red+memorySummary+"1 process")
	assertContains(t, shown, "\n"+yellow+"The OOM killer killed 1 process of other programs")

	shown, plain = run(0)
	headline, _, _ = strings.Cut(plain, "\n")

	assertContains(t, shown, green+headline+reset+"\n")
	assertContains(t, shown, "; failed/interrupted: 0; ")
	assertContains(t, shown, "\n  "+green+stepCompleted+reset+": ")
	assertLacks(t, shown, red+"failed", red+"GLUS")
}

func TestTheColorsTellAnErrorFromAWarningAndARetryFromAFailure(t *testing.T) {
	t.Parallel()

	colors := palette{reset: "<>", red: "<red>", green: "<green>", yellow: "<yellow>"}

	var command job

	command.run = newRunner(io.Discard, io.Discard, nil)
	command.run.colors = colors
	command.records = []stepRecord{
		{state: stepCompleted, title: "one", index: 0, status: 0, seconds: 1},
		{state: stepInterrupted, title: "two", index: 1, status: 130, seconds: 1},
		{state: stepSkipped, title: "three", index: 2, status: 0, seconds: 0},
	}

	for _, item := range []struct {
		step   string
		status int
	}{{step: "0", status: 1}, {step: "1", status: 130}, {step: "0", status: 0}} {
		var record commandRecord

		record.label, record.step, record.status = emergeFn, item.step, item.status
		command.run.commands = append(command.run.commands, record)
	}

	want := []string{
		"  <green>completed<>: one (1s, exit 0)", "  <yellow>interrupted: two (1s, exit 130)<>",
		"  skipped: three (0s, exit 0)", "Commands:", "  <yellow>emerge: 0s, exit 1<>", "  <red>emerge: 0s, exit 130<>",
		"  emerge: 0s, exit 0",
	}
	if got := concat(command.stepLines(), command.commandLines()); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}

	messages := entry("app-misc/bad-1", "WARN: setup", "first") + entry("app-misc/bad-1", "ERROR: postinst", "second") +
		entry("app-misc/fair-1", "WARN: postinst", "third")

	want = []string{
		"Package warnings and errors (all their messages are in " + messagesFile + "):",
		"  <red>app-misc/bad-1 (WARN: setup, ERROR: postinst)<>", "    first", "    second",
		"  <yellow>app-misc/fair-1 (WARN: postinst)<>", "    third",
	}
	if got := messageSummary(messages, colors); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// oldRun is a finished run of glus in the log directory, from hours ago.
func oldRun(t *testing.T, fix *fixture, name string, marked, finished bool, age time.Duration) {
	t.Helper()

	dir := filepath.Join("logs", name)
	fix.write(t, filepath.Join(dir, "x"), "")

	if marked {
		fix.write(t, filepath.Join(dir, marker), "")
	}

	if finished {
		fix.write(t, filepath.Join(dir, summaryTx), "GLUS on host: success (exit 0)\n")
	}

	when := time.Now().Add(-age)

	err := os.Chtimes(filepath.Join(fix.dir, dir), when, when)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRetentionRemovesOnlyFinishedRunsOfGlus(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	oldRun(t, fix, "run-old", true, true, 5*24*time.Hour)
	oldRun(t, fix, "run-unfinished", true, false, 5*24*time.Hour)
	oldRun(t, fix, "run-foreign", false, true, 5*24*time.Hour)
	oldRun(t, fix, "run-recent", true, true, time.Hour)
	// As find -mtime +1 does, a run counts whole days of age: one of 47 hours is a day old.
	oldRun(t, fix, "run-edge", true, true, 47*time.Hour)
	fix.link(t, "logs/run-link", filepath.Join(fix.dir, "logs", "run-old"))

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, "--log-retention-days", "1"), 0)

	for name, kept := range map[string]bool{
		"run-old": false, "run-unfinished": true, "run-foreign": true, "run-recent": true, "run-link": true,
		"run-edge": true,
	} {
		if fix.exists(filepath.Join("logs", name)) != kept {
			t.Errorf("%s: kept %v", name, !kept)
		}
	}
}

func TestRotationKeepsTheNewestRuns(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		conf, option string
		kept         int
	}{
		{"", "", 10},
		{"log_rotations: 4", "", 4},
		{"log_rotations: 4", "--log-rotations=3", 3},
		{"log_rotations: 0", "", 13},
	} {
		fix := newFixture(t, test.conf)

		for index := range 12 {
			oldRun(t, fix, fmt.Sprintf("run-old-%02d", index), true, true, time.Hour-time.Duration(index)*time.Second)
		}

		oldRun(t, fix, "run-unfinished", true, false, 2*time.Hour)
		oldRun(t, fix, "run-foreign", false, true, 2*time.Hour)

		args := []string{packagesOnlyFlag, "sys-libs/readline", quietFlag, colorOff}
		if test.option != "" {
			args = append(args, test.option)
		}

		assertStatus(t, fix.run(t, args...), 0)

		runs, err := filepath.Glob(filepath.Join(fix.dir, "logs", "run-*", summaryTx))
		if err != nil || len(runs) != test.kept+1 {
			t.Errorf("%+v: %d runs with a summary, %v", test, len(runs), err)
		}

		for index := range 12 {
			kept := fix.exists(filepath.Join("logs", fmt.Sprintf("run-old-%02d", index)))
			if kept != (index >= 13-test.kept) {
				t.Errorf("%+v: run-old-%02d kept %v", test, index, kept)
			}
		}
	}
}

func TestALogDirectoryThatCannotBeCreatedStopsTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.write(t, "logs", "not a directory")

	got := fix.run(t, noSync, colorOff)
	assertStatus(t, got, 1)
	assertContains(t, got.stderr, "Unable to create the persistent run log directory: mkdir ")

	if calls := fix.calls(t, emergeFn); len(calls) > 0 {
		t.Fatalf("emerge ran: %q", calls)
	}
}

func TestAnotherRunHoldsTheLock(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	// flock locks belong to open files: a second open of the lock in the same process conflicts like another run.
	first := newJob(newSettings(variables(fix.env)), fix.sys, newRunner(io.Discard, io.Discard, fix.env), io.Discard)
	first.set.validate(func(string) bool { return true })

	if status := first.initialize(); status != 0 {
		t.Fatalf("first: %d", status)
	}

	defer func() {
		err := first.lock.Close()
		if err != nil {
			t.Error(err)
		}
	}()

	got := fix.run(t, noSync, noSec, colorOff)
	assertStatus(t, got, lockBusy)
	assertContains(t, got.stderr, "Another glus run holds "+filepath.Join(fix.dir, "lock"))
}

func TestTheCommandsHoldTheLockUntilTheRunEnds(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	readlink, err := exec.LookPath("readlink")
	if err != nil {
		t.Fatal(err)
	}

	fix.link(t, "bin/readlink", readlink)
	// emerge leaves a process behind, which keeps the open lock.
	fix.behave(t, emergeFn, `for fd in /proc/$$/fd/*; do readlink "$fd"; done >>"$FAKES/fds"
sleep 5 >/dev/null 2>&1 &`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
	assertContains(t, fix.read(t, "fds"), filepath.Join(fix.dir, "lock")+"\n")
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
}

func TestQuietTargetedRunSummarizesCommandTimes(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	got := fix.run(t, packagesOnlyFlag, "sys-libs/readline", colorOff, quietFlag)

	assertStatus(t, got, 0)
	assertLacks(t, got.stdout, "Fake emerge:")
	assertContains(t, got.stdout, "Update selected packages: sys-libs/readline")

	for _, pattern := range []string{`\n  emerge \(fetch\): \d+s, exit 0\n`, `\n  emerge: \d+s, exit 0\n`} {
		if !regexp.MustCompile(pattern).MatchString(got.stdout) {
			t.Errorf("no %s in:\n%s", pattern, got.stdout)
		}
	}
}

func TestEmailAndSlackGetTheResult(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: always\nemail: admin@example.com\n")
	fix.behave(t, sendmailFn, `cat >"$FAKES/mail"`)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 0)

	summary := fix.runFile(t, summaryTx)
	if to, subject, body := readMail(t, fix.read(t, "mail")); to != "admin@example.com" ||
		!strings.HasPrefix(subject, "GLUS result on ") || !strings.HasSuffix(subject, ": exit 0") || body != summary {
		t.Errorf("mail to %q, %q:\n%s", to, subject, body)
	}

	if mails := fix.calls(t, sendmailFn); !slices.Equal(mails, []string{"sendmail -i -t"}) {
		t.Fatalf("mails %q", mails)
	}

	if notes := fix.runFile(t, "notifications.log"); notes != "Email: sent\nSlack: sent\n" {
		t.Errorf("notifications: %q", notes)
	}

	var message slackMessage

	err := json.Unmarshal([]byte(fix.runFile(t, "slack.json")), &message)
	if err != nil || message.Blocks[0].Text.Type != "plain_text" {
		t.Fatalf("slack.json: %+v, %v", message, err)
	}

	head := strings.Join(strings.SplitAfter(summary, "\n")[:4], "")
	if message.Blocks[0].Text.Text != strings.TrimSuffix(head, "\n") {
		t.Errorf("Slack got %q", message.Blocks[0].Text.Text)
	}

	sent := fix.slack.received()
	if len(sent) != 1 || !strings.HasPrefix(sent[0], webhook+"\n") {
		t.Fatalf("Slack got %q", sent)
	}

	for _, log := range []string{"slack.json", summaryTx, "commands.tsv", "notifications.log"} {
		assertLacks(t, fix.runFile(t, log), secret)
	}

	assertLacks(t, got.stdout+got.stderr, secret)
}

func TestNotificationPolicy(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		notify string
		status int
		sent   bool
	}{
		{"failures", 0, false}, {"failures", 2, true}, {always, 0, true}, {never, 2, false},
	} {
		fix := newFixture(t, "slack_webhook: "+webhook+"\n")
		fix.setenv("MOCK_EXIT", strconv.Itoa(test.status))

		assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, "--notify", test.notify), test.status)

		if sent := len(fix.slack.received()) == 1; sent != test.sent {
			t.Errorf("%+v: sent %v", test, sent)
		}
	}
}

func TestFailedNotificationsKeepTheStatus(t *testing.T) {
	t.Parallel()

	for _, status := range []int{0, 2} {
		fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: always\nemail: a@example.com\n")
		fix.setenv("MOCK_EXIT", strconv.Itoa(status))
		fix.behave(t, sendmailFn, "exit 1")
		fix.slack.reply = "invalid_token"

		got := fix.run(t, noSync, noSec, colorOff, quietFlag)
		assertStatus(t, got, status)
		assertContains(t, got.stderr, "Email notification failed; update exit status is unchanged",
			"Slack notification failed; update exit status is unchanged")
		assertLacks(t, got.stdout+got.stderr, secret)

		if notes := fix.runFile(t, "notifications.log"); notes != "Email: failed\nSlack: failed\n" {
			t.Errorf("notifications: %q", notes)
		}
	}
}

func TestNoSlackOverridesGlusConf(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: always\n")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, "--no-slack"), 0)

	if sent := fix.slack.received(); len(sent) > 0 {
		t.Fatalf("Slack got %q", sent)
	}
}

func TestTheWebhookDoesNotReachTheCommands(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: never\n")
	fix.setenv("GLUS_SLACK_WEBHOOK", webhook)
	fix.behave(t, emergeFn, `env >>"$FAKES/environment"`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
	assertContains(t, fix.read(t, "environment"), "LC_ALL=C\n", "NOCOLOR=true\n", "NO_COLOR=1\n")
	assertLacks(t, fix.read(t, "environment"), secret)
}

// TestSlackGetsTheSummaryAsWritten checks that, as glus.sh's json_string did, the message keeps &, < and >.
func TestSlackGetsTheSummaryAsWritten(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	var out strings.Builder

	job := develJob(t, fix, &out)
	job.set.slackWebhook = webhook
	job.run.logs = t.TempDir()
	file := filepath.Join(job.run.logs, summaryTx)

	err := os.WriteFile(file, []byte("GLUS on a&b: <ok>\n\"two\"\nthree\nfour\nfive\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	if !job.postSlack(t.Context(), file, nil) {
		t.Fatalf("not sent: %s", out.String())
	}

	sent := fix.slack.received()
	if len(sent) != 1 {
		t.Fatalf("Slack got %q", sent)
	}

	assertContains(t, sent[0], `"text":"GLUS on a&b: <ok>\n\"two\"\nthree\nfour"}`)
}
