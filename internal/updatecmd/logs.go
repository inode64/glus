package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// lockBusy is the exit status when another run holds the lock, as EX_TEMPFAIL.
	lockBusy = 75
	// marker tells a run directory of glus from anything else in the log directory. It holds partialRun for a run
	// that does not bring the whole system up to date.
	marker     = ".glus-run"
	partialRun = "partial\n"
	summary    = "summary.txt"
	// stepsFile and commandsFile list the steps and the commands of a run, one per line, as they end.
	stepsFile    = "steps.tsv"
	commandsFile = "commands.tsv"
	day          = 24 * time.Hour
	// Signals end a run with these statuses.
	hangupStatus    = 129
	interruptStatus = 130
	terminateStatus = 143
)

// initialize takes the lock and creates the log directory of a run that changes the system, as glus.sh's
// initialize_run did. It returns an exit status.
func (j *job) initialize() int {
	lockName := lockPath(j.sys, j.set.vars)
	if !filepath.IsAbs(lockName) || isSymlink(lockName) {
		j.run.error("Lock path must be absolute and must not be a symlink")

		return refused
	}

	var err error

	j.lock, err = os.OpenFile(lockName, os.O_WRONLY|os.O_APPEND|os.O_CREATE, logMode) //nolint:gosec // The lock.
	if err != nil {
		j.run.error("Unable to open the lock " + lockName + ": " + err.Error())

		return refused
	}

	err = syscall.Flock(int(j.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		j.run.error("Another glus run holds " + lockName)

		return lockBusy
	}

	return j.createLogs()
}

// lockPath is the lock that the runs of this user take, as glus.sh's initialize_run named it.
func lockPath(sys *system, vars map[string]string) string {
	if value, found := vars["GLUS_LOCK_FILE"]; found {
		return value
	}

	if !isDir(sys.lockDir) || !accessible(sys.lockDir, writable) {
		return filepath.Join(cmp.Or(vars["TMPDIR"], "/tmp"), "glus-"+strconv.Itoa(os.Getuid())+".lock")
	}

	return filepath.Join(sys.lockDir, "glus.lock")
}

func (j *job) createLogs() int {
	dir := j.set.logDir

	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		j.run.error("Unable to create the persistent run log directory")

		return refused
	}

	logs, err := os.MkdirTemp(dir, j.set.logPrefix()+time.Now().UTC().Format("20060102T150405Z")+"-*")
	if err != nil {
		j.run.error("Unable to create the persistent run log directory")

		return refused
	}

	kind := ""
	if j.set.partial() {
		kind = partialRun
	}

	for name, content := range map[string]string{marker: kind, stepsFile: "", commandsFile: ""} {
		err = errors.Join(err, appendFile(filepath.Join(logs, name), content))
	}

	if err != nil {
		j.run.error("Unable to initialize the run logs")

		return refused
	}

	j.run.logs, j.started = logs, time.Now()
	j.pruneLogs()
	j.run.info("Run logs: " + logs)

	return 0
}

// finalize ends a run: it unmounts, completes the record of the steps, writes the summary, shows it and sends
// it. It returns the exit status of the run, which an unmount that fails turns into a failure.
func (j *job) finalize(ctx context.Context, status int) int {
	// glus.sh ran the steps in a worker: the end of the run, in the main shell, ran outside any step.
	j.run.step = ""

	// The news are read before the unmounts: their text is in the trees.
	news := j.newsSummary()

	if !j.releaseMounts() && status == 0 {
		status = 1
	}

	state := "success"

	switch status {
	case 0:
	case hangupStatus, interruptStatus, terminateStatus:
		state = "interrupted"
	default:
		state = stepFailed
	}

	// A step that a signal stopped could not record its end: it gets the run's, and the rest are skipped.
	stopped := len(j.records)

	for index := stopped; index < len(j.plan); index++ {
		if index == stopped {
			seconds := 0
			if j.active == index {
				seconds = int(time.Since(j.activeStarted).Seconds())
			}

			j.record(
				stepRecord{state: state, title: j.plan[index].title, index: index, status: status, seconds: seconds},
			)
		} else {
			j.record(stepRecord{
				state: stepSkipped, title: j.plan[index].title + " (run stopped)", index: index, status: 0, seconds: 0,
			})
		}
	}

	j.notes = concat(j.oomSummary(), j.collectMessages(), news, j.staleSummary())
	text := j.summary(state, status)

	err := appendFile(filepath.Join(j.run.logs, summary), text)
	if err != nil {
		j.run.error("Unable to write the summary: " + err.Error())
	}

	say(j.run.out, text)
	j.notify(ctx, status)
	j.finishCheck(ctx, status, text)
	j.pruneLogs()

	return status
}

// summary words the end of the run, as glus.sh's summary.txt did.
func (j *job) summary(state string, status int) string {
	counts := map[string]int{}
	for _, result := range j.records {
		counts[result.state]++
	}

	// Whatever did not complete and was not skipped failed or was interrupted.
	failed := len(j.records) - counts[stepCompleted] - counts[stepSkipped]

	lines := []string{
		fmt.Sprintf("%s on %s: %s (exit %d)", j.set.title(), hostName(), state, status),
		fmt.Sprintf("Duration: %ds", int(time.Since(j.started).Seconds())),
		fmt.Sprintf("Completed: %d; failed/interrupted: %d; skipped: %d", counts[stepCompleted], failed,
			counts[stepSkipped]),
		"Logs: " + j.run.logs,
	}

	if len(j.unmountFailed) > 0 {
		lines = append(lines, "Still mounted: "+strings.Join(j.unmountFailed, " "))
	}

	for _, result := range j.records {
		lines = append(lines, fmt.Sprintf("  %s: %s (%ds, exit %d)", result.state, result.title, result.seconds,
			result.status))
	}

	if len(j.run.commands) > 0 {
		lines = append(lines, "Commands:")

		for _, command := range j.run.commands {
			lines = append(lines, fmt.Sprintf("  %s: %ds, exit %d", command.label, command.seconds, command.status))
		}
	}

	lines = append(lines, j.notes...)

	return strings.Join(lines, "\n") + "\n"
}

// pruneLogs removes old runs of the command: those older than the retention, then all but the newest of the
// rotation, the current run included. A run that did not finish, or that glus did not mark, is never removed.
func (j *job) pruneLogs() {
	if j.set.retention > 0 {
		for _, run := range j.finishedRuns() {
			if int(time.Since(run.modified)/day) > j.set.retention {
				j.removeRun(run.name)
			}
		}
	}

	if j.set.rotations == 0 {
		return
	}

	runs := j.finishedRuns()
	slices.SortStableFunc(runs, func(one, other logRun) int { return other.modified.Compare(one.modified) })

	for index, run := range runs {
		// One place is the current run's.
		if index+2 > j.set.rotations {
			j.removeRun(run.name)
		}
	}
}

// logRun is a finished run in the log directory.
type logRun struct {
	modified time.Time
	name     string
}

func (j *job) finishedRuns() []logRun {
	entries, err := os.ReadDir(j.set.logDir)
	if err != nil {
		return nil
	}

	runs := make([]logRun, 0, len(entries))

	for _, entry := range entries {
		name := filepath.Join(j.set.logDir, entry.Name())
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), j.set.logPrefix()) || name == j.run.logs ||
			!isRegular(filepath.Join(name, marker)) || !isRegular(filepath.Join(name, summary)) {
			continue
		}

		info, err := entry.Info()
		if err == nil {
			runs = append(runs, logRun{modified: info.ModTime(), name: name})
		}
	}

	return runs
}

func (j *job) removeRun(name string) {
	err := os.RemoveAll(name)
	if err != nil {
		j.run.warn("Unable to remove the old run logs: " + err.Error())
	}
}

func isDir(name string) bool {
	info, err := os.Stat(name)
	if err != nil {
		return false
	}

	return info.IsDir()
}

func isRegular(name string) bool {
	info, err := os.Stat(name)
	if err != nil {
		return false
	}

	return info.Mode().IsRegular()
}

func isSymlink(name string) bool {
	info, err := os.Lstat(name)
	if err != nil {
		return false
	}

	return info.Mode().Type() == os.ModeSymlink
}

// hostName names this host in the summary and the notifications.
func hostName() string {
	host, err := os.Hostname()
	if err != nil {
		return "localhost"
	}

	return host
}
