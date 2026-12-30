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

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/internal/cli"
)

const (
	// lockBusy is the exit status when another run holds the lock, as EX_TEMPFAIL.
	lockBusy = 75
	// marker tells a run directory of glus from anything else in the log directory. It holds partialRun for a run
	// that does not bring the whole system up to date.
	marker     = ".glus-run"
	partialRun = "partial\n"
	// summary is empty until the run ends.
	summary = "summary.txt"
	// summarySpace is the room that a run keeps on the disk for its summary.
	summarySpace = 64 << 10
	// stepsFile and commandsFile list the steps and the commands of a run, one per line, as they end.
	stepsFile    = "steps.tsv"
	commandsFile = "commands.tsv"
	day          = 24 * time.Hour
	// interruptStatus ends a run whose list of -i was closed, as a Ctrl-C does.
	interruptStatus = 130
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

	j.run.held = []*os.File{j.lock}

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
		j.run.error("Unable to create the persistent run log directory: " + err.Error())

		return refused
	}

	logs, err := os.MkdirTemp(dir, j.set.logPrefix()+time.Now().UTC().Format("20060102T150405Z")+"-*")
	if err != nil {
		j.run.error("Unable to create the persistent run log directory: " + err.Error())

		return refused
	}

	kind := ""
	if j.set.partial() {
		kind = partialRun
	}

	for name, content := range map[string]string{marker: kind, stepsFile: "", commandsFile: ""} {
		err = errors.Join(err, appendFile(filepath.Join(logs, name), content))
	}

	err = errors.Join(err, reserve(filepath.Join(logs, summary), summarySpace))
	if err != nil {
		j.run.error("Unable to initialize the run logs: " + err.Error())

		return refused
	}

	j.run.logs, j.started = logs, time.Now()
	j.pruneLogs()
	j.run.info("Run logs: " + logs)

	return 0
}

// reserve creates the empty file name with room for size bytes: the build that fills the disk is the one whose summary
// is needed most. A file system that cannot reserve space keeps the empty file alone.
func reserve(name string, size int64) error {
	file, err := openLog(name)
	if err != nil {
		return err
	}

	err = unix.Fallocate(int(file.Fd()), unix.FALLOC_FL_KEEP_SIZE, 0, size)
	for errors.Is(err, unix.EINTR) {
		err = unix.Fallocate(int(file.Fd()), unix.FALLOC_FL_KEEP_SIZE, 0, size)
	}

	if errors.Is(err, unix.EOPNOTSUPP) {
		err = nil
	}

	return errors.Join(err, file.Close())
}

// finalize ends a run: it unmounts, completes the record of the steps, writes the summary, shows it and sends
// it. It returns the exit status of the run, which an unmount that fails turns into a failure.
func (j *job) finalize(ctx context.Context, status int) int {
	// glus.sh ran the steps in a worker: the end of the run, in the main shell, ran outside any step.
	j.run.step = ""

	// The news and the profile are read before the unmounts: they are in the trees.
	news := j.newsSummary()
	memory := j.oomSummary()

	if !j.releaseMounts() && status == 0 {
		status = 1
	}

	state := "success"

	switch {
	case status == 0:
	// The status of a signal does not tell one: emerge ends itself with SIGTERM when it cannot write its log.
	case j.signalled, status == interruptStatus:
		state = stepInterrupted
	default:
		state = stepFailed
	}

	// A step that a signal stopped could not record its end: it gets the run's, and the rest are skipped.
	if stopped := len(j.records); stopped < len(j.plan) {
		seconds := 0
		if j.active == stopped {
			seconds = int(time.Since(j.activeStarted).Seconds())
		}

		j.record(
			stepRecord{state: state, title: j.plan[stopped].title, index: stopped, status: status, seconds: seconds},
		)
		j.skipFrom(stopped+1, "run stopped")
	}

	failures, heads := j.failureSummary()
	j.notes = concat(j.clientSummary(), failures, j.skipSummary(), memory, j.collectMessages(), news,
		j.run.colors.problems(j.staleSummary()))
	colored := j.summary(state, status)
	// Only a terminal shows the colors: not the file, nor the mail and the check that get the text.
	text := cli.Uncolored(colored)

	err := appendFile(filepath.Join(j.run.logs, summary), text)
	if err != nil {
		j.run.error("Unable to write the summary: " + err.Error())
	}

	say(j.run.out, colored)
	j.notify(ctx, status, heads)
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

	colors := j.run.colors

	problems := fmt.Sprintf("failed/interrupted: %d", failed)
	if failed > 0 {
		problems = colors.paint(colors.red, problems)
	}

	lines := []string{
		colors.paint(
			j.stateColor(state),
			fmt.Sprintf("%s on %s: %s (exit %d)", j.set.title(), hostName(), state, status),
		),
		fmt.Sprintf("Duration: %ds", int(time.Since(j.started).Seconds())),
		fmt.Sprintf("Completed: %d; %s; skipped: %d", counts[stepCompleted], problems, counts[stepSkipped]),
		"Logs: " + j.run.logs,
	}

	if len(j.unmountFailed) > 0 {
		lines = append(lines, colors.paint(colors.red, "Still mounted: "+strings.Join(j.unmountFailed, " ")))
	}

	lines = concat(lines, j.stepLines(), j.commandLines(), j.notes)

	return strings.Join(lines, "\n") + "\n"
}

// stateColor is the color of what ended in state: that of a problem, or green.
func (j *job) stateColor(state string) string {
	switch state {
	case stepFailed:
		return j.run.colors.red
	case stepInterrupted:
		return j.run.colors.yellow
	default:
		return j.run.colors.green
	}
}

// stepLines tell how each step ended: whole in color those that did not end well, to find them among the others.
func (j *job) stepLines() []string {
	colors := j.run.colors
	lines := make([]string, 0, len(j.records))

	for _, result := range j.records {
		state, rest := result.state, fmt.Sprintf(": %s (%ds, exit %d)", result.title, result.seconds, result.status)

		switch state {
		case stepCompleted:
			state = colors.paint(colors.green, state)
		case stepSkipped:
		default:
			state, rest = colors.paint(j.stateColor(state), state+rest), ""
		}

		lines = append(lines, "  "+state+rest)
	}

	return lines
}

// commandLines tell how each command ended: in red those that failed, or in yellow when their step ended well, as with
// a download that passed when retried.
func (j *job) commandLines() []string {
	if len(j.run.commands) == 0 {
		return nil
	}

	colors := j.run.colors
	lines := []string{"Commands:"}

	for _, command := range j.run.commands {
		line := fmt.Sprintf("%s: %ds, exit %d", command.label, command.seconds, command.status)

		switch {
		case command.status == 0:
		case j.stepPassed(command.step):
			line = colors.paint(colors.yellow, line)
		default:
			line = colors.paint(colors.red, line)
		}

		lines = append(lines, "  "+line)
	}

	return lines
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
			!isRegular(filepath.Join(name, marker)) || !hasSummary(name) {
			continue
		}

		info, err := entry.Info()
		if err == nil {
			runs = append(runs, logRun{modified: info.ModTime(), name: name})
		}
	}

	return runs
}

// hasSummary tells whether the run of the log directory dir ended.
func hasSummary(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, summary))
	if err != nil {
		return false
	}

	return info.Mode().IsRegular() && info.Size() > 0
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
