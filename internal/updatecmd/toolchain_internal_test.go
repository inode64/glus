package updatecmd

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	installedState = "installed"
	selectorUpdate = "eselect python update --python3"
)

// toolchainCalls are the calls that update_devel makes when eselect has the python module.
func toolchainCalls() []string {
	return []string{
		"etc-update -p", "binutils-config latest", envUpdateFn, "gcc-config latest", envUpdateFn, selectorUpdate,
		"etc-update --automode -5 /etc/python-exec", selectorUpdate,
	}
}

// develJob is a job of the fixture that would run update_devel, with its output to out.
func develJob(t *testing.T, fix *fixture, out *strings.Builder) *job {
	t.Helper()

	set := newSettings(variables(fix.env))
	set.validate(func(string) bool { return true })

	return newJob(set, fix.sys, newRunner(out, out, fix.env), out)
}

func TestToolchainIsSelectedInOrderAndReachesTheBuilds(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.fake(t, "eselect")
	// The shell that reads /etc/profile counts its own level, here one more as the trap keeps it from ending in
	// exec: the builds keep the level of the run, 3, and add theirs.
	fix.setenv("SHLVL", "3")
	fix.write(t, "profile", "trap true EXIT\nexport GLUS_TEST_PROFILE=loaded\n")
	fix.behave(t, emergeFn, `printf 'profile %s%s\n' "$GLUS_TEST_PROFILE" "$SHLVL" >>"$FAKES/calls"`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	calls := slices.DeleteFunc(fix.calls(t, etcUpdateFn, "binutils-config", "gcc-config", envUpdateFn, "eselect",
		"profile"), func(call string) bool { return call == "eselect modules has python" })

	want := append([]string{"etc-update --automode -5 /etc/portage"}, toolchainCalls()...)

	// The builds of the first update follow the toolchain, with the environment of /etc/profile.
	if len(calls) <= len(want) || !slices.Equal(calls[:len(want)], want) || calls[len(want)] != "profile loaded4" {
		t.Fatalf("calls:\n%s", strings.Join(calls, "\n"))
	}

	for _, call := range calls {
		if strings.HasPrefix(call, "profile") && call != "profile loaded4" {
			t.Errorf("a build without the profile: %q", call)
		}
	}
}

func TestEachToolchainFailureStopsIt(t *testing.T) {
	t.Parallel()

	// Two more steps read /etc/profile.
	for failAt := 1; failAt <= len(toolchainCalls())+2; failAt++ {
		fix := newFixture(t, "")
		fix.fake(t, "eselect")

		count := `count=$(($(cat "$FAKES/count" 2>/dev/null || echo 0) + 1)); echo "$count" >"$FAKES/count"`
		fix.write(t, "profile", fmt.Sprintf("%s; [ \"$count\" -ne %d ]", count, failAt))

		for _, name := range []string{etcUpdateFn, "binutils-config", "gcc-config", envUpdateFn, "eselect"} {
			fix.behave(t, name, fmt.Sprintf(`[ "$*" != "modules has python" ] || exit 0
%s; [ "$count" -ne %d ] || exit 42`, count, failAt))
		}

		var out strings.Builder

		status := develJob(t, fix, &out).updateDevel(&out)
		steps, err := strconv.Atoi(strings.TrimSpace(fix.read(t, "count")))

		if status == 0 || err != nil || steps != failAt {
			t.Errorf("failure %d: status %d, %d steps (%v)", failAt, status, steps, err)
		}
	}
}

func TestThePythonSelectorIsOptional(t *testing.T) {
	t.Parallel()

	for _, available := range []string{installedState, "missing-module", "missing-command"} {
		fix := newFixture(t, "")
		if available != "missing-command" {
			fix.fake(t, "eselect")
			fix.behave(t, "eselect", fmt.Sprintf(`[ "$*" != "modules has python" ] || [ %s = installed ] || exit 1`,
				available))
		}

		var out strings.Builder

		status := develJob(t, fix, &out).updateDevel(&out)
		if status != 0 {
			t.Fatalf("%s: status %d", available, status)
		}

		calls := strings.Join(fix.calls(t, "eselect", etcUpdateFn), "\n")
		assertContains(t, calls, "etc-update --automode -5 /etc/python-exec")

		updates := strings.Count(calls, selectorUpdate)
		if updates != counted(available == installedState, 2) {
			t.Errorf("%s: %d updates", available, updates)
		}

		skipped := strings.Contains(out.String(), "Skipping Python selector update")
		if skipped != (available != installedState) {
			t.Errorf("%s: %q", available, out.String())
		}
	}
}

func TestSimulationsDoNotSelectTheToolchain(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{pretendFlag, "-f", "--debug"} {
		fix := newFixture(t, "")

		assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, mode), 0)

		if calls := fix.calls(t, "binutils-config", "gcc-config", envUpdateFn); len(calls) > 0 {
			t.Errorf("%s: calls %q", mode, calls)
		}
	}
}

func TestBinaryOnlyRunsSkipPerl(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{onlyMode, autoOnly} {
		fix := newFixture(t, "")
		withPackages(t, fix, true)

		assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, "--binary", mode), 0)

		var perl []string

		for line := range strings.Lines(fix.runFile(t, "steps.tsv")) {
			row := strings.Split(line, "\t")
			if strings.HasPrefix(row[4], "Update Perl packages") {
				perl = row
			}
		}

		if len(perl) == 0 || perl[1] != stepSkipped || perl[2] != "0" ||
			!strings.Contains(perl[4], "Binary-only policy") {
			t.Errorf("%s: Perl step %q", mode, perl)
		}

		assertContains(t, fix.runFile(t, summaryTx), "Binary-only policy")
		assertLacks(t, fix.runFile(t, "commands.tsv"), perlCall)

		if calls := fix.calls(t, "portageq"); slices.Contains(calls, "portageq envvar EMERGE_DEFAULT_OPTS") {
			t.Errorf("%s: calls %q", mode, calls)
		}
	}
}

func TestASignalStopsTheCommandAndWhatItStarted(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `sleep 60 & echo "$!" >"$FAKES/child.pid"; wait`)

	signals := make(chan os.Signal, 1)
	done := make(chan outcome, 1)

	go func() { done <- fix.runWith(t, signals, noSync, noSec, colorOff) }()

	child := waitForChild(t, fix)

	signals <- syscall.SIGTERM

	// The child keeps the output open: the run only ends this soon when the signal reaches it too.
	var got outcome

	select {
	case got = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not stop")
	}

	assertStatus(t, got, 143)

	// The child is gone, or a zombie that its parent's end leaves to init.
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", child))
	if err == nil && strings.Fields(string(stat))[2] != "Z" {
		t.Errorf("child %d still runs: %s", child, stat)
	}

	assertContains(t, fix.runFile(t, summaryTx), "interrupted (exit 143)", "  interrupted: Update portage (",
		"(run stopped)")
	assertLacks(t, got.stderr, "Failed to fetch packages")

	if logs := fix.runFiles(t, "command-*.log"); len(logs) == 0 {
		t.Fatal("no command logs")
	}
}

// emerge ends itself with SIGTERM when it cannot write its log, as on a full disk.
func TestACommandThatASignalEndedFailsTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, `kill -TERM "$$"`)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 143)
	assertContains(t, got.stdout, ": failed (exit 143)\n", "\n  failed: Update portage (", "(previous step failed)")
	assertLacks(t, got.stdout, "interrupted (exit", "interrupted: Update")
}

func TestASignalDoesNotWaitForADaemonThatACommandLeft(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	// In a process group of its own, no signal of the run reaches it, and it keeps the output of the command open.
	fix.behave(t, emergeFn, `set -m; sleep 60 & echo "$!" >"$FAKES/child.pid"`)

	signals := make(chan os.Signal, 1)
	done := make(chan outcome, 1)

	go func() { done <- fix.runWith(t, signals, noSync, noSec, colorOff) }()

	child := waitForChild(t, fix)

	t.Cleanup(func() {
		err := syscall.Kill(child, syscall.SIGKILL)
		if err != nil {
			t.Error(err)
		}
	})

	signals <- syscall.SIGTERM

	select {
	case got := <-done:
		assertStatus(t, got, 143)
	case <-time.After(20 * time.Second):
		t.Fatal("the run waits for the daemon")
	}
}

// waitForChild waits for the fake emerge's child to start, and returns its process ID.
func waitForChild(t *testing.T, fix *fixture) int {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		pid, err := strconv.Atoi(strings.TrimSpace(fix.read(t, "child.pid")))
		if err == nil {
			return pid
		}
	}

	t.Fatal("the fake emerge did not start")

	return 0
}
