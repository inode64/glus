package updatecmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const (
	diagnostic = `echo diagnostic-output; echo diagnostic-error >&2; exit "$1"`
	diagOut    = "diagnostic-output\n"
	diagErr    = "diagnostic-error\n"
)

// testRunner is a runner whose commands log to a directory of the test and find the real tools of the system.
func testRunner(t *testing.T) (*runner, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	fix := newFixture(t, "")
	run := newRunner(&stdout, &stderr, fix.env)
	run.logs = t.TempDir()

	return run, &stdout, &stderr
}

func TestACommandThatCannotBeRecordedIsReported(t *testing.T) {
	t.Parallel()

	run, _, stderr := testRunner(t)

	// A full file system takes the log of the command, which is empty, but not what its .meta file says. Mounting
	// needs "unshare -rm".
	err := syscall.Mount("glus-test", run.logs, "tmpfs", 0, "size=4k")
	if err != nil {
		t.Skip("mount tmpfs: ", err)
	}

	t.Cleanup(func() {
		unmountErr := syscall.Unmount(run.logs, syscall.MNT_DETACH)
		if unmountErr != nil {
			t.Error(unmountErr)
		}
	})

	err = os.WriteFile(filepath.Join(run.logs, "full"), bytes.Repeat([]byte("x"), 4096), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	ran := false
	status := run.command(commandFlags{}, []string{"internal"}, func(io.Writer) int {
		ran = true

		return 0
	})

	if status != refused || ran || !strings.Contains(stderr.String(), "Unable to record the command") {
		t.Errorf("status %d, ran %t, error output %q", status, ran, stderr)
	}
}

func TestQuietFailureShowsTheLastTwentyLinesAndKeepsTheLog(t *testing.T) {
	t.Parallel()

	run, stdout, stderr := testRunner(t)
	run.quiet = true

	status := run.command(commandFlags{}, []string{
		bashFn, "-c", `for ((i=1; i<=50; i++)); do printf "diagnostic-%s\n" "$i"; done; exit 42`,
	}, nil)
	if status != 42 || stdout.Len() > 0 {
		t.Fatalf("status %d, stdout %q", status, stdout)
	}

	all := make([]string, 0, 50)
	for number := 1; number <= 50; number++ {
		all = append(all, fmt.Sprintf("diagnostic-%d\n", number))
	}

	got := strings.SplitAfter(stderr.String(), "\n")
	if !strings.HasPrefix(got[0], "[ERROR] Command failed (exit 42): ") || strings.Join(got[1:], "") !=
		strings.Join(all[30:], "") {
		t.Fatalf("stderr:\n%s", stderr)
	}

	logs, err := filepath.Glob(filepath.Join(run.logs, "command-standalone-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs %v, %v", logs, err)
	}

	content, err := os.ReadFile(logs[0])
	if err != nil || string(content) != strings.Join(all, "") {
		t.Fatalf("log %q, %v", content, err)
	}
}

func TestCommandOutputGoesWhereGlusShSentIt(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name                      string
		wantOut, wantErr, lackErr []string
		status                    int
		flags                     commandFlags
		quiet, pretend            bool
	}{
		{
			name: "quiet failure", wantOut: nil, wantErr: []string{"[ERROR] Command failed (exit 7): ", diagOut, diagErr},
			lackErr: nil, status: 7, flags: commandFlags{pretendSafe: false, discard: false}, quiet: true,
			pretend: false,
		},
		{
			name: "quiet success", wantOut: nil, wantErr: nil, lackErr: nil, status: 0,
			flags: commandFlags{pretendSafe: false, discard: false}, quiet: true, pretend: false,
		},
		{
			name: "discarded failure", wantOut: []string{"[INFO] bash -c "}, wantErr: []string{diagErr}, lackErr: nil,
			status: 7, flags: commandFlags{pretendSafe: false, discard: true}, quiet: false, pretend: false,
		},
		{
			name: "pretend", wantOut: nil, wantErr: []string{diagErr}, lackErr: nil, status: 7,
			flags: commandFlags{pretendSafe: true, discard: false}, quiet: true, pretend: true,
		},
		{
			name: "verbose failure", wantOut: []string{diagOut, diagErr}, wantErr: nil, lackErr: []string{diagOut, diagErr},
			status: 7, flags: commandFlags{pretendSafe: false, discard: false}, quiet: false, pretend: false,
		},
	} {
		run, stdout, stderr := testRunner(t)
		run.quiet, run.pretend = test.quiet, test.pretend

		status := run.command(test.flags, []string{bashFn, "-c", diagnostic, bashFn, strconv.Itoa(test.status)}, nil)
		if status != test.status {
			t.Errorf("%s: status %d", test.name, status)
		}

		if test.quiet && stdout.Len() > 0 || test.status == 0 && stderr.Len() > 0 {
			t.Errorf("%s: stdout %q, stderr %q", test.name, stdout, stderr)
		}

		assertContains(t, stdout.String(), test.wantOut...)
		assertContains(t, stderr.String(), test.wantErr...)
		assertLacks(t, stderr.String(), test.lackErr...)

		if strings.Count(stdout.String(), diagErr) > 1 {
			t.Errorf("%s: output repeated: %q", test.name, stdout)
		}
	}
}

func TestPretendSkipsCommandsThatChangeTheSystem(t *testing.T) {
	t.Parallel()

	run, stdout, _ := testRunner(t)
	run.pretend = true

	status := run.command(commandFlags{}, []string{bashFn, "-c", "exit 3"}, nil)
	if status != 0 {
		t.Fatalf("status %d", status)
	}

	assertContains(t, stdout.String(), "[INFO] Skipping command in pretend mode\n")
}

func TestExitStatusesAreTheShells(t *testing.T) {
	t.Parallel()

	run, _, _ := testRunner(t)
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")

	err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		args []string
		want int
	}{
		{[]string{bashFn, "-c", "kill -TERM $$"}, 143},
		{[]string{bashFn, "-c", "exit 5"}, 5},
		{[]string{"no-such-program-xyz"}, notFound},
		{[]string{filepath.Join(dir, "missing")}, notFound},
		{[]string{plain}, notExecutable},
	} {
		if run.quietly(test.args[0], test.args[1:]...) {
			t.Errorf("%q succeeded", test.args)
		}

		if got := run.exec(test.args, nil, &bytes.Buffer{}, &bytes.Buffer{}); got != test.want {
			t.Errorf("%q: got %d, want %d", test.args, got, test.want)
		}
	}
}

func TestOutputTrimsTheTrailingNewlines(t *testing.T) {
	t.Parallel()

	run, _, _ := testRunner(t)

	out, status := run.output([]string{bashFn, "-c", `printf 'a\n\nb\n\n\n'`}, &bytes.Buffer{})
	if out != "a\n\nb" || status != 0 {
		t.Fatalf("got %q, %d", out, status)
	}
}

func TestACommandEndsWithTheOutputOfWhatItLeavesBehind(t *testing.T) {
	t.Parallel()

	run, _, _ := testRunner(t)

	var out bytes.Buffer

	script := `(sleep 0.3; echo late; echo error >&2) & echo soon; exit 3`

	status := run.exec([]string{bashFn, "-c", script}, nil, &out, &out)
	if status != 3 || out.String() != "soon\nlate\nerror\n" {
		t.Fatalf("status %d, output %q", status, out.String())
	}
}
