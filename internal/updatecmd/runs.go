package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/stale"
)

const statusUsage = `usage: glus status [--log-dir DIR]

Tells whether a run of glus update, sync, clean, maintain or clients is in progress: the process that runs it, the steps
that it finished, the command that it runs and what it mounted. Otherwise, it tells how the last run ended. It
reads the lock and the run logs, and takes no lock: it cannot delay or stop a run.

Options:
  --log-dir DIR   the run logs, instead of log_dir of glus.yml or /var/log/glus

Run it as the user that runs glus, whose lock it looks at.

Exit status: 0 no run in progress, 1 a run in progress, 2 usage errors, 3 the lock or the logs cannot be read.
`

const logsUsage = `usage: glus logs [--log-dir DIR] [RUN [STEP]]

Without RUN, lists the runs of glus update, sync, clean, maintain and clients in the log directory, oldest first:
when each started, the command, how it ended and the directory of its logs. With RUN, shows the summary of that run,
or what an unfinished run recorded, and the log of each command with its step. With STEP too, shows the output of
the commands of that step.

Arguments:
  RUN    last, the newest run; update, sync, clean, maintain or clients, the newest run of that command; or the name
         of a run directory, or a part of it that names one run, such as 20261204T1152
  STEP   the number of a step, as steps.tsv and the list of commands count them, or standalone for the commands
         that run outside the steps, such as the mounts

Options:
  --log-dir DIR   the run logs, instead of log_dir of glus.yml or /var/log/glus

Exit status: 0 success, 2 usage errors or a RUN or STEP that names nothing, 3 the logs cannot be read.
`

const (
	procLocks = "/proc/locks"
	// The fields of a line of /proc/locks: its number, the kind of lock, its mode and access, the process that
	// holds it, and the device and inode of the file.
	lockKindField = 1
	lockPIDField  = 4
	lockFileField = 5
	// lockReads is how many times the locks are read before none is taken to hold a file: the kernel gives them in
	// parts, and a lock released between two parts makes it leave out another one that is still held.
	lockReads = 10
	// A device number splits into its major and minor numbers as glibc's major() and minor() split it.
	minorLowBits  = 0xff
	majorLowBits  = 0xfff
	majorLowShift = 8
	minorHighMove = 12
	majorHighMove = 32
	// The states of a run that has no summary.
	stateRunning    = "running"
	stateUnfinished = "unfinished"
	timeLayout      = "2006-01-02 15:04:05 MST"
	stepFields      = 5
)

var (
	errUnknownRun = errors.New("no run matches")
	errManyRuns   = errors.New("several runs match")
	errNoStep     = errors.New("the run has no command in step")

	// runName is the name of a run directory: the command, or "run" for update, and when it started, in UTC.
	runName = regexp.MustCompile(`^([a-z]+)-(\d{8}T\d{6}Z)-`)
	// headline is the first line of a summary: the command, unless it is update, the host, the state and the
	// exit status.
	headline = regexp.MustCompile(`^GLUS(?: [a-z]+)? on .*: ([a-z]+) \(exit (\d+)\)$`)
)

// runRecord is a run in the log directory, as its directory and summary tell it.
type runRecord struct {
	started  time.Time
	problem  error
	dir      string
	command  string
	state    string
	status   string
	duration string
	finished bool
	// partial tells a run that did not bring the whole system up to date.
	partial bool
}

// name is the command of the run, marked as partial when the run did not bring the whole system up to date, as one
// that pretended: such a run is not the update that the host needs.
func (r runRecord) name() string {
	if r.partial {
		return r.command + " (partial)"
	}

	return r.command
}

// commandLog is the log of a command of a run, as its .meta file tells it.
type commandLog struct {
	ended    time.Time
	log      string
	step     string
	command  string
	exit     string
	duration string
}

// ending tells how the command ended, with its exit status and how long it took, or that it is still running.
func (c commandLog) ending() string {
	if c.exit == "" {
		return "running"
	}

	return "exit " + c.exit + ", " + c.duration
}

// places are where the runs keep their lock and logs.
type places struct {
	lock, logs string
}

// The commands that read the runs.
const (
	statusCommand  = "glus status"
	logsCommand    = "glus logs"
	metricsCommand = "glus metrics"
	queueCommand   = "glus queue"
)

// runCommands are the commands whose runs keep logs.
func runCommands() []string {
	return []string{updateCommand, syncCommand, cleanCommand, maintainCommand, clientsCommand}
}

// The commands that check the system, by their names after glus and in full, and those that doctor proposes.
const (
	auditName     = "audit"
	doctorName    = "doctor"
	auditCommand  = "glus " + auditName
	doctorCommand = "glus " + doctorName
	syncHint      = "glus " + syncCommand
	updateHint    = "glus " + updateCommand
	maintainHint  = "glus " + maintainCommand
)

// Status runs "glus status" with args, the arguments after the command name, and returns the exit status.
func Status(_ context.Context, args []string, stdout, stderr io.Writer) int {
	return showStatus(args, os.Environ(), stdout, stderr, defaultSystem())
}

// Logs runs "glus logs" with args, the arguments after the command name, and returns the exit status.
func Logs(_ context.Context, args []string, stdout, stderr io.Writer) int {
	return showLogs(args, os.Environ(), stdout, stderr, defaultSystem())
}

// runsNow is the process that holds the lock of a run, or 0, and the runs whose logs are kept.
func runsNow(where *places) (int, []runRecord, error) {
	holder, err := lockHolder(procLocks, where.lock)
	if err != nil {
		return 0, nil, err
	}

	runs, err := readRuns(where.logs, holder != 0)
	if err != nil {
		return holder, nil, err
	}

	// With the lock held only the newest run can be active. Otherwise status
	// looks back as far as the last completed run.
	for _, run := range slices.Backward(runs) {
		if run.problem != nil {
			return holder, nil, run.problem
		}

		if holder != 0 || run.finished {
			break
		}
	}

	return holder, runs, nil
}

func showStatus(args, env []string, stdout, stderr io.Writer, sys *system) int {
	where, rest, status := locate(statusCommand, statusUsage, args, env, stdout, stderr, sys)
	if where == nil {
		return status
	}

	if len(rest) > 0 {
		return cli.Usage(stdout, stderr, statusCommand, statusUsage, fmt.Errorf("%w %s", cli.ErrArgument, rest[0]))
	}

	holder, runs, err := runsNow(where)
	if err != nil {
		return cli.Fail(stderr, statusCommand, err, cli.ExitIncomplete)
	}

	if holder == 0 {
		return cli.Write(stdout, idleReport(runs), cli.ExitOK)
	}

	return cli.Write(stdout, activeReport(lockOwner(holder, where.lock), where, runs, sys), cli.ExitFound)
}

func showLogs(args, env []string, stdout, stderr io.Writer, sys *system) int {
	where, rest, status := locate(logsCommand, logsUsage, args, env, stdout, stderr, sys)
	if where == nil {
		return status
	}

	// RUN and STEP.
	const words = 2

	if len(rest) > words {
		return cli.Usage(stdout, stderr, logsCommand, logsUsage, fmt.Errorf("%w %s", cli.ErrArgument, rest[words]))
	}

	holder, err := lockHolder(procLocks, where.lock)
	if err != nil {
		holder = 0
	}

	runs, err := readRuns(where.logs, holder != 0)
	if err != nil {
		return cli.Fail(stderr, logsCommand, err, cli.ExitIncomplete)
	}

	if len(rest) == 0 {
		return listRuns(runs, stdout, stderr)
	}

	run, err := findRun(runs, rest[0])
	if err != nil {
		return cli.Fail(stderr, logsCommand, err, cli.ExitUsage)
	}

	logs := readCommandLogs(run.dir)
	if len(rest) == 1 {
		if run.problem != nil {
			return cli.Fail(stderr, logsCommand, run.problem, cli.ExitIncomplete)
		}

		return cli.Write(stdout, showRun(run, logs), cli.ExitOK)
	}

	text, err := showStep(logs, rest[1])
	if errors.Is(err, errNoStep) {
		return cli.Fail(stderr, logsCommand, err, cli.ExitUsage)
	}

	if err != nil {
		status = cli.Fail(stderr, logsCommand, err, cli.ExitIncomplete)
	}

	return cli.Write(stdout, text, status)
}

// locate is locateRuns for a command without options of its own.
func locate(command, usage string, args, env []string, stdout, stderr io.Writer, sys *system,
) (*places, []string, int) {
	return locateRuns(cli.Flags(command), usage, args, env, stdout, stderr, sys)
}

// locateRuns reads the options of a command that reads the runs, flags and those of all of them, and glus.yml, into
// where the runs keep their lock and logs, and returns them with the arguments. Without them, the command is over
// with the status returned.
func locateRuns(flags *flag.FlagSet, usage string, args, env []string, stdout, stderr io.Writer, sys *system,
) (*places, []string, int) {
	command := flags.Name()
	logDir := flags.String("log-dir", "", "")

	err := flags.Parse(args)
	if err != nil {
		return nil, nil, cli.Usage(stdout, stderr, command, usage, err)
	}

	vars := variables(env)

	_, err = commandConf(command, vars, stderr, sys)
	if err != nil {
		return nil, nil, cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	return &places{lock: lockPath(sys, vars), logs: cmp.Or(*logDir, newSettings(vars).logDir)}, flags.Args(),
		cli.ExitOK
}

// lockHolder is the process that holds the lock at path, as /proc/locks tells it: 0 when none holds it. The lock
// is not taken: a run that starts meanwhile must not find it held.
func lockHolder(locks, path string) (int, error) {
	var info syscall.Stat_t

	err := syscall.Stat(path, &info)
	if errors.Is(err, syscall.ENOENT) {
		return 0, nil
	}

	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", path, err)
	}

	major, minor := deviceNumbers(info.Dev)
	file := fmt.Sprintf("%02x:%02x:%d", major, minor, info.Ino)

	for range lockReads {
		content, err := os.ReadFile(locks) //nolint:gosec // The locks of the system.
		if err != nil {
			return 0, fmt.Errorf("read the locks: %w", err)
		}

		pid := holderIn(string(content), file)
		if pid != 0 {
			return pid, nil
		}
	}

	return 0, nil
}

// holderIn is the process that holds the lock of file, its device and inode, in locks, the lines of /proc/locks: 0 for
// none, and -1 for one without a number.
func holderIn(locks, file string) int {
	for line := range strings.Lines(locks) {
		// A process that waits for a lock has "->" after the number, and then the fields of the lock it waits for.
		fields := strings.Fields(line)
		if len(fields) <= lockFileField || fields[lockKindField] != "FLOCK" || fields[lockFileField] != file {
			continue
		}

		// Outside the first PID namespace, a process that is gone has no number.
		pid, err := strconv.Atoi(fields[lockPIDField])
		if err != nil || pid <= 0 {
			return -1
		}

		return pid
	}

	return 0
}

// lockOwner is the process that holds the lock at path that taker took: taker while it keeps the file open, and
// otherwise the first process that keeps it open and whose parent does not, 0 if none can be seen. flock(1), as
// glus.sh used it, takes the lock for its shell and ends, so /proc/locks names a process that is gone, or that
// reused its number.
func lockOwner(taker int, path string) int {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}

	if taker > 0 && holds(taker, info) {
		return taker
	}

	pids, err := stale.PIDs(procDir)
	if err != nil {
		return 0
	}

	for _, pid := range pids {
		if holds(pid, info) && !holds(parent(pid), info) {
			return pid
		}
	}

	return 0
}

// processFile is the file name of the directory of process pid in /proc.
func processFile(pid int, name string) string {
	return filepath.Join(procDir, strconv.Itoa(pid), name)
}

// holds tells whether process pid keeps the file open.
func holds(pid int, info os.FileInfo) bool {
	dir := processFile(pid, "fd")

	fds, err := os.ReadDir(dir)
	if err != nil {
		return false
	}

	for _, fd := range fds {
		other, err := os.Stat(filepath.Join(dir, fd.Name()))
		if err == nil && os.SameFile(info, other) {
			return true
		}
	}

	return false
}

// parent is the parent of process pid, 0 when it cannot be read.
func parent(pid int) int {
	content, err := os.ReadFile(processFile(pid, "status"))
	if err != nil {
		return 0
	}

	number, _ := lineNumber(string(content), "PPid:")

	return number
}

func deviceNumbers(dev uint64) (uint64, uint64) {
	major := (dev>>majorLowShift)&majorLowBits | (dev>>majorHighMove)&^majorLowBits
	minor := dev&minorLowBits | (dev>>minorHighMove)&^minorLowBits

	return major, minor
}

// readRuns lists the runs of glus in dir, oldest first. When a run holds the lock, it is the newest one, unless this
// one finished and only has its notifications left: an older one that did not finish was killed.
func readRuns(dir string, locked bool) ([]runRecord, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []runRecord{}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the run logs: %w", err)
	}

	runs := make([]runRecord, 0, len(entries))

	for _, entry := range entries {
		match := runName.FindStringSubmatch(entry.Name())
		path := filepath.Join(dir, entry.Name())

		if match == nil || !entry.IsDir() || !isRegular(filepath.Join(path, marker)) {
			continue
		}

		started, err := time.Parse("20060102T150405Z", match[2])
		if err != nil {
			continue
		}

		runs = append(runs, readRun(path, cmp.Or(strings.TrimPrefix(match[1], "run"), updateCommand), started))
	}

	slices.SortFunc(runs, func(one, other runRecord) int {
		return cmp.Or(one.started.Compare(other.started), strings.Compare(one.dir, other.dir))
	})

	if last := len(runs) - 1; locked && last >= 0 && runs[last].state == stateUnfinished {
		runs[last].state = stateRunning
	}

	return runs, nil
}

// localTime is when the run started, in the time of the host, which its administrator reads.
func (r runRecord) localTime() string {
	return localTime(r.started)
}

func localTime(when time.Time) string {
	return when.Local().Format(timeLayout) //nolint:gosmopolitan // The host's time zone, not a translation.
}

// ended is when the run ended, as its summary tells how long it took. A run that was cut short has none: it went on
// at least until its last command began or ended.
func (r runRecord) ended() time.Time {
	took, err := time.ParseDuration(r.duration)
	if err == nil {
		return r.started.Add(took)
	}

	last := r.started

	for _, log := range readCommandLogs(r.dir) {
		if log.ended.After(last) {
			last = log.ended
		}
	}

	return last
}

func readRun(dir, command string, started time.Time) runRecord {
	kind, err := os.ReadFile(filepath.Join(dir, marker)) //nolint:gosec // The marker of the run logs.

	run := runRecord{
		started: started, dir: dir, command: command, state: stateUnfinished, status: "-", duration: "-",
		finished: false, partial: string(kind) == partialRun, problem: err,
	}
	if err != nil {
		run.state = stateUnknown

		return run
	}

	content, err := os.ReadFile(filepath.Join(dir, summary)) //nolint:gosec // A summary of the run logs.
	// The shell wrote the summary only at the end. Newer runs reserve an empty file.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		run.state, run.problem = stateUnknown, err

		return run
	}

	if err != nil || len(content) == 0 {
		return run
	}

	run.finished, run.state = true, "?"

	// Only the first two lines describe this run. The rest can quote other output.
	title, rest, _ := strings.Cut(string(content), "\n")
	if match := headline.FindStringSubmatch(title); match != nil {
		run.state, run.status = match[1], match[2]
	}

	duration, _, _ := strings.Cut(rest, "\n")
	if seconds, found := strings.CutPrefix(duration, "Duration: "); found {
		run.duration = seconds
	}

	return run
}

// readCommandLogs are the commands of a run in the order they ended, the one that runs last.
func readCommandLogs(dir string) []commandLog {
	// A log directory can contain glob characters such as brackets.
	metas, err := fs.Glob(os.DirFS(dir), commandLogPrefix+"*"+commandLogSuffix+metaSuffix)
	if err != nil {
		return nil
	}

	logs := make([]commandLog, 0, len(metas))

	for _, base := range metas {
		meta := filepath.Join(dir, base)

		info, err := os.Stat(meta)
		if err != nil {
			continue
		}

		content, err := os.ReadFile(meta) //nolint:gosec // A file of the run logs.
		if err != nil {
			continue
		}

		entry := commandLog{
			ended: info.ModTime(), log: strings.TrimSuffix(meta, metaSuffix), step: "", command: "", exit: "",
			duration: "",
		}

		for line := range strings.Lines(string(content)) {
			name, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ": ")
			switch name {
			case "Step":
				entry.step = value
			case "Command":
				entry.command = strings.TrimSpace(value)
			case "Exit":
				entry.exit = value
			case "Duration":
				entry.duration = value
			}
		}

		logs = append(logs, entry)
	}

	// commands.tsv lists the commands as they ended, one after the other; a command that runs is not there yet. The
	// times of the files are a fallback only: a copy of the logs may round them.
	order := endedOrder(dir)

	slices.SortFunc(logs, func(one, other commandLog) int {
		return cmp.Or(cmp.Compare(order(one.log), order(other.log)), one.ended.Compare(other.ended),
			strings.Compare(one.log, other.log))
	})

	return logs
}

// endedOrder is the place of a command log in commands.tsv, after every listed log for one that is not listed.
func endedOrder(dir string) func(log string) int {
	content, err := os.ReadFile(filepath.Join(dir, commandsFile)) //nolint:gosec // A file of the run logs.
	if err != nil {
		content = nil
	}

	places := map[string]int{}

	for line := range strings.Lines(string(content)) {
		fields := strings.Split(line, "\t")
		if len(fields) > 1 {
			places[fields[1]] = len(places)
		}
	}

	return func(log string) int {
		place, found := places[filepath.Base(log)]
		if !found {
			return len(places)
		}

		return place
	}
}

func idleReport(runs []runRecord) string {
	lines := []string{"No glus run is in progress."}

	for _, run := range slices.Backward(runs) {
		if run.finished {
			lines = append(lines, fmt.Sprintf("Last run: %s, %s, started %s, %s", run.name(), run.state,
				run.localTime(), run.duration), "Logs: "+run.dir)

			break
		}

		lines = append(lines, "Unfinished: "+run.dir+": no summary, so the run was killed or the host stopped")
	}

	return strings.Join(lines, "\n") + "\n"
}

func activeReport(holder int, where *places, runs []runRecord, sys *system) string {
	process := "a process that glus status cannot see; run it as the user that runs glus"
	if holder > 0 {
		process = "pid " + strconv.Itoa(holder)

		line, err := os.ReadFile(processFile(holder, "cmdline"))
		if err == nil {
			process += ", " + strings.TrimSpace(strings.ReplaceAll(string(line), "\x00", " "))
		}
	}

	lines := []string{"A glus run is in progress: " + process}

	run, found := runInProgress(runs)
	if !found {
		return strings.Join(append(lines, "Its logs are not in "+where.logs), "\n") + "\n"
	}

	logs := readCommandLogs(run.dir)
	lines = append(lines, fmt.Sprintf("Command: %s, started %s, %s ago", run.name(),
		run.localTime(), time.Since(run.started).Round(time.Second)), "Logs: "+run.dir)
	lines = append(lines, stepLines(run.dir)...)

	if running, found := runningCommand(logs); found {
		lines = append(lines, fmt.Sprintf("Running: step %s, for %s: %s", running.step,
			time.Since(running.ended).Round(time.Second), running.command), "  Log: "+running.log)

		// Only Portage logs each merge as it begins and ends, on the system that merges.
		if sys.release.Family != distro.Debian && running.isLocal() {
			lines = append(lines, mergeLines(sys, running)...)
		}
	}

	if mounted := mountedBy(logs); len(mounted) > 0 {
		lines = append(lines, "Mounted by the run: "+strings.Join(mounted, " "))
	}

	return strings.Join(lines, "\n") + "\n"
}

// runInProgress is the one of runs that has not ended, and whether there is one.
func runInProgress(runs []runRecord) (runRecord, bool) {
	index := slices.IndexFunc(runs, func(run runRecord) bool { return run.state == stateRunning })
	if index < 0 {
		return runRecord{}, false
	}

	return runs[index], true
}

// runningCommand is the command of logs that has not ended, whose .meta was written when it started, and whether
// there is one.
func runningCommand(logs []commandLog) (commandLog, bool) {
	for _, entry := range slices.Backward(logs) {
		if entry.exit == "" {
			return entry, true
		}
	}

	return commandLog{}, false
}

// isLocal tells whether the command runs on this host, not on a client.
func (c commandLog) isLocal() bool {
	return !strings.HasPrefix(c.command, sshProgram+" ")
}

// stepLines are the steps that a run recorded, with their numbers, as its summary words them.
func stepLines(dir string) []string {
	content, err := os.ReadFile(filepath.Join(dir, stepsFile)) //nolint:gosec // A file of the run logs.
	if err != nil {
		return nil
	}

	var lines []string

	for line := range strings.Lines(string(content)) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", stepFields)
		if len(fields) == stepFields {
			lines = append(lines, fmt.Sprintf("  %s %s: %s (%ss, exit %s)", fields[0], fields[1], fields[4], fields[3],
				fields[2]))
		}
	}

	return lines
}

// mountedBy is what the mounts of a run mounted and its unmounts did not unmount yet.
func mountedBy(logs []commandLog) []string {
	var mounted []string

	for _, entry := range logs {
		words := strings.Fields(entry.command)
		if entry.step != standalone || entry.exit != "0" || len(words) < 2 {
			continue
		}

		target := words[len(words)-1]

		switch strings.Join(words[:len(words)-1], " ") {
		case mount, sermoctl + " " + mount:
			mounted = append(mounted, target)
		case umountTool, sermoctl + " " + umountTool:
			mounted = slices.DeleteFunc(mounted, func(one string) bool { return one == target })
		}
	}

	return mounted
}

func listRuns(runs []runRecord, stdout, stderr io.Writer) int {
	if len(runs) == 0 {
		return cli.Write(stdout, "No runs.\n", cli.ExitOK)
	}

	var text strings.Builder

	const gap = 2 // The spaces between the columns.

	table := tabwriter.NewWriter(&text, 0, 0, gap, ' ', 0)
	lines := []string{"STARTED\tCOMMAND\tSTATE\tEXIT\tDURATION\tLOGS"}

	status := cli.ExitOK

	for _, run := range runs {
		if run.problem != nil {
			status = cli.Fail(stderr, logsCommand, run.problem, cli.ExitIncomplete)
		}

		lines = append(lines, strings.Join([]string{
			run.localTime(), run.name(), run.state, run.status, run.duration,
			filepath.Base(run.dir),
		}, "\t"))
	}

	_, err := io.WriteString(table, strings.Join(lines, "\n")+"\n")
	if err == nil {
		err = table.Flush()
	}

	if err != nil {
		return cli.Fail(stderr, logsCommand, err, cli.ExitIncomplete)
	}

	return cli.Write(stdout, text.String(), status)
}

// findRun is the run that ref names: last, a command for its newest run, or a part of the name of one run.
func findRun(runs []runRecord, ref string) (runRecord, error) {
	found := matchRuns(runs, ref)

	switch len(found) {
	case 0:
		return runRecord{}, fmt.Errorf("%w %s", errUnknownRun, ref) //nolint:exhaustruct // No run.
	case 1:
		return found[0], nil
	default:
		return runRecord{}, fmt.Errorf("%w %s: give more of the name", errManyRuns, ref) //nolint:exhaustruct // No run.
	}
}

// matchRuns are the runs that ref may name. A whole name or path names its run alone.
func matchRuns(runs []runRecord, ref string) []runRecord {
	if ref == "last" {
		if len(runs) == 0 {
			return nil
		}

		return runs[len(runs)-1:]
	}

	if slices.Contains(runCommands(), ref) {
		for _, run := range slices.Backward(runs) {
			if run.command == ref {
				return []runRecord{run}
			}
		}

		return nil
	}

	var found []runRecord

	for _, run := range runs {
		if filepath.Base(run.dir) == ref || run.dir == ref {
			return []runRecord{run}
		}

		if strings.Contains(filepath.Base(run.dir), ref) {
			found = append(found, run)
		}
	}

	return found
}

// showRun is the summary of a finished run, or the steps that an unfinished one recorded, and its command logs.
func showRun(run runRecord, logs []commandLog) string {
	var lines []string

	content, err := os.ReadFile(filepath.Join(run.dir, summary))
	if err == nil && len(content) > 0 {
		lines = append(lines, strings.TrimSuffix(string(content), "\n"))
	} else {
		lines = append(lines, fmt.Sprintf("%s %s: %s, started %s", run.name(), filepath.Base(run.dir), run.state,
			run.localTime()), "Logs: "+run.dir)
		lines = append(lines, stepLines(run.dir)...)
	}

	if len(logs) > 0 {
		lines = append(lines, "Command logs:")
	}

	for _, entry := range logs {
		lines = append(lines, fmt.Sprintf("  step %s: %s (%s) %s", entry.step, entry.command, entry.ending(),
			filepath.Base(entry.log)))
	}

	return strings.Join(lines, "\n") + "\n"
}

// showStep is the output of the commands of a step, each after its command and how it ended.
func showStep(logs []commandLog, step string) (string, error) {
	var (
		parts    []string
		problems []error
	)

	for _, entry := range logs {
		if entry.step != step {
			continue
		}

		output, err := os.ReadFile(entry.log)
		if err != nil {
			problems = append(problems, err)
			output = []byte("(unreadable: " + err.Error() + ")\n")
		}

		parts = append(parts, "==> "+entry.log+": "+entry.command+" ("+entry.ending()+")\n"+string(output))
	}

	if len(parts) == 0 {
		return "", fmt.Errorf("%w %s", errNoStep, step)
	}

	return strings.Join(parts, "\n"), errors.Join(problems...)
}
