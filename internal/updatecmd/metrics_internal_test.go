package updatecmd

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

var errNoReading = errors.New("no reading")

// metrics runs glus metrics with the logs of the fixture.
func (f *fixture) metrics(t *testing.T, args ...string) outcome {
	t.Helper()

	return f.show(t, func(args, env []string, stdout, stderr io.Writer, sys *system) int {
		return showMetrics(t.Context(), args, env, stdout, stderr, sys)
	}, append([]string{"--log-dir", filepath.Join(f.dir, "logs")}, args...)...)
}

// endedRun is a run in the logs that ended as result tells, or was cut short without one.
func endedRun(t *testing.T, fix *fixture, name, kind, result string) {
	t.Helper()

	fix.write(t, filepath.Join("logs", name, marker), kind)

	if result != "" {
		fix.write(t, filepath.Join("logs", name, summary), result)
	}
}

func TestMetricsTellTheRunsAndTheTree(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(filepath.Join(portagetest.MainLocation, timestampFile), "Sun, 04 Jan 2026 03:00:00 +0000\n")
	// An update of world with emerge, a day after the glus update that failed.
	tree.File("/var/log/emerge.log",
		"1767409200:  *** emerge --update --deep world\n1767409260:  *** exiting successfully.\n")

	endedRun(t, fix, "run-20260101T030000Z-1", "", "GLUS on host: success (exit 0)\nDuration: 90s\n")
	endedRun(t, fix, "run-20260102T030000Z-2", "", failedUpdate)
	endedRun(t, fix, "run-20260102T040000Z-3", partialRun, successfulUpdate)
	endedRun(t, fix, "clean-20260101T040000Z-4", "", "GLUS clean on host: success (exit 0)\nDuration: 5s\n")
	endedRun(t, fix, "sync-20260101T050000Z-5", "", "")

	// The run in progress has not ended: the one before it is the last.
	endedRun(t, fix, "run-20260104T030000Z-6", "", "")
	holdLock(t, fix)

	const want = `# HELP glus_last_run_duration_seconds How long the last run of the command took, unless it was cut short.
# TYPE glus_last_run_duration_seconds gauge
glus_last_run_duration_seconds{command="clean"} 5
glus_last_run_duration_seconds{command="update"} 3600
# HELP glus_last_run_start_timestamp_seconds When the last run of the command that ended or was cut short started.
# TYPE glus_last_run_start_timestamp_seconds gauge
glus_last_run_start_timestamp_seconds{command="clean"} 1767240000
glus_last_run_start_timestamp_seconds{command="sync"} 1767243600
glus_last_run_start_timestamp_seconds{command="update"} 1767322800
# HELP glus_last_run_success Whether the last run of the command succeeded.
# TYPE glus_last_run_success gauge
glus_last_run_success{command="clean"} 1
glus_last_run_success{command="sync"} 0
glus_last_run_success{command="update"} 0
# HELP glus_last_successful_run_start_timestamp_seconds When the last run of the command that succeeded started.
# TYPE glus_last_successful_run_start_timestamp_seconds gauge
glus_last_successful_run_start_timestamp_seconds{command="clean"} 1767240000
glus_last_successful_run_start_timestamp_seconds{command="update"} 1767236400
# HELP glus_last_system_update_timestamp_seconds When the last update of the system that succeeded started, with ` +
		`glus update or with emerge.
# TYPE glus_last_system_update_timestamp_seconds gauge
glus_last_system_update_timestamp_seconds 1767409200
# HELP glus_run_in_progress Whether a run of glus is in progress.
# TYPE glus_run_in_progress gauge
glus_run_in_progress 1
# HELP glus_tree_timestamp_seconds When the main Gentoo repository was synced, or the newest package list of apt ` +
		`was published.
# TYPE glus_tree_timestamp_seconds gauge
glus_tree_timestamp_seconds 1767495600
`

	got := fix.metrics(t)
	assertStatus(t, got, cli.ExitOK)

	if got.stdout != want || got.stderr != "" {
		t.Errorf("glus metrics wrote\n%s\nand on stderr %q; want\n%s", got.stdout, got.stderr, want)
	}
}

func TestMetricsOnDebianTellThePackageLists(t *testing.T) {
	t.Parallel()

	fix := debianDoctorFixture(t)
	endedRun(t, fix, "run-20260101T030000Z-1", "", successfulUpdate)

	published := time.Unix(1767495600, 0)

	err := os.Chtimes(filepath.Join(fix.sys.root, aptLists, "archive.ubuntu.com_ubuntu_dists_bionic_InRelease"),
		published, published)
	if err != nil {
		t.Fatal(err)
	}

	got := fix.metrics(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "\nglus_run_in_progress 0\n", "\nglus_tree_timestamp_seconds 1767495600\n",
		"\nglus_last_system_update_timestamp_seconds 1767236400\n")
}

// TestMetricsLeaveOutWhatTheyCannotRead checks that a part that cannot be read costs its own metrics alone, and that
// the command fails only without any.
func TestMetricsLeaveOutWhatTheyCannotRead(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	fix.write(t, "logs", "not a directory")

	got := fix.metrics(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stderr, "glus metrics: read the run logs: ")

	if !strings.Contains(got.stdout, "\nglus_tree_timestamp_seconds ") || strings.Contains(got.stdout, "glus_run_") {
		t.Errorf("without the run logs, glus metrics wrote\n%s", got.stdout)
	}

	tree.File(filepath.Join(portagetest.MainLocation, timestampFile), "no time\n")

	got = fix.metrics(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stderr, "read the run logs: ", timestampFile+": parsing time ")

	if got.stdout != "" {
		t.Errorf("without a reading, glus metrics wrote\n%s", got.stdout)
	}
}

func TestMetricsRefuseAnArgument(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	got := fix.metrics(t, "update")
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus metrics: unexpected argument update\n", metricsUsage)
}

// TestGatherDoesNotWaitForAPartThatHangs checks that a tree whose server is gone does not take the other metrics.
func TestGatherDoesNotWaitForAPartThatHangs(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	hung := make(chan struct{})

	defer close(hung)

	metrics, problems := gather(ctx, func(context.Context) reading {
		return reading{metrics: []metric{single("glus_test", "A test.", 1)}, err: errNoReading}
	}, func(context.Context) reading {
		// The other part was read long before the time ran out.
		time.AfterFunc(100*time.Millisecond, func() { cancel(errMetricsTimeout) })
		<-hung

		return reading{metrics: nil, err: nil}
	})

	if len(metrics) != 1 || len(problems) != 2 || problems[0] != errNoReading.Error() ||
		problems[1] != errMetricsTimeout.Error() {
		t.Errorf("gather() = %v, %q", metrics, problems)
	}
}

// Somebody updated world with emerge, and the next glus update failed: glus_last_system_update went back to the glus
// update that succeeded before both, as if nothing had updated the system since.
func TestAFailedRunKeepsTheUpdateThatEmergeDidBefore(t *testing.T) {
	t.Parallel()

	const metric = "\nglus_last_system_update_timestamp_seconds "

	fix, tree := doctorFixture(t, "")
	tree.File(emergeLog, "1767409200:  *** emerge --update --deep world\n1767409260:  *** exiting successfully.\n")
	endedRun(t, fix, "run-20260101T030000Z-1", "", successfulUpdate)
	assertContains(t, fix.metrics(t).stdout, metric+"1767409200\n")

	endedRun(t, fix, "run-20260105T030000Z-2", "", failedUpdate)
	assertContains(t, fix.metrics(t).stdout, metric+"1767409200\n")

	// The update of world of a run that failed later counts as the run.
	endedRun(t, fix, "run-20260103T025000Z-3", "", failedUpdate)
	assertContains(t, fix.metrics(t).stdout, metric+"1767236400\n")
}

func TestMetricsStopAtAnUnreadableRunWhenLookingForSuccess(t *testing.T) {
	t.Parallel()

	const name = "run-20260102T030000Z-2"

	fix := debianDoctorFixture(t)
	endedRun(t, fix, "run-20260101T030000Z-1", "", successfulUpdate)
	endedRun(t, fix, name, "", "")
	fix.write(t, filepath.Join("logs", name, summary, "other"), "")
	endedRun(t, fix, "run-20260103T030000Z-3", "", failedUpdate)

	got := fix.metrics(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, `glus_last_run_success{command="update"} 0`,
		`glus_last_run_duration_seconds{command="update"} 3600`)
	assertContains(t, got.stderr, filepath.Join(name, summary))
	assertLacks(t, got.stdout, "glus_last_successful_run_start_timestamp_seconds",
		"glus_last_system_update_timestamp_seconds")
}
