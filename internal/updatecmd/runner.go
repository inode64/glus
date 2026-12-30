package updatecmd

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/inode64/glus/internal/cli"
)

const (
	// A shell reports these statuses for a program it cannot run and one it does not find.
	notExecutable = 126
	notFound      = 127
	// signalBase plus the signal number is the status of a process that a signal ended.
	signalBase = 128
	// refused is the status of a command that a cancelled run does not start.
	refused = 1
	// tailLines is how much of a failed command's output a quiet run shows.
	tailLines = 20
	// pollInterval is how often a cancellation looks whether the stopped processes are gone.
	pollInterval = 100 * time.Millisecond
	// standalone names the step of the commands that run outside the steps, as mounts.
	standalone = "standalone"
	logMode    = 0o600
)

var errCancelled = errors.New("the run is cancelled")

// palette holds the escape sequences of the colors of the messages, empty without color.
type palette struct {
	reset, red, green, yellow string
}

// paint is text in color, one of those of the palette.
func (p palette) paint(color, text string) string {
	return color + text + p.reset
}

// problems are lines that tell what somebody has to do, in yellow.
func (p palette) problems(lines []string) []string {
	painted := make([]string, len(lines))
	for index, line := range lines {
		painted[index] = p.paint(p.yellow, line)
	}

	return painted
}

// commandFlags change how command runs one: pretendSafe runs it in pretend mode too, discard keeps its output off
// the terminal, in the log alone.
type commandFlags struct {
	pretendSafe, discard bool
}

// The log of a command is command-STEP-RANDOM.log, in the logs of its run, and its .meta file tells the command and
// how it ended.
const (
	commandLogPrefix = "command-"
	commandLogSuffix = ".log"
	metaSuffix       = ".meta"
)

// commandRecord is a line of commands.tsv, kept for the summary.
type commandRecord struct {
	label string
	// log is the output of the command, which tells why it failed.
	log string
	// step is the index of the step of the plan that ran the command, or empty.
	step    string
	seconds int
	status  int
	// remote tells that the command ran on a client, whose build logs this host cannot read.
	remote bool
}

// runner runs the commands of a run as glus.sh's "command" did: it shows them, runs them unless the run only
// plans or pretends, keeps their output in a log of their own and records how they ended. Each command gets a
// process group, which stop ends with everything the command started.
type runner struct {
	out, errOut io.Writer
	// done is closed when the run is cancelled, and ended once what it ran is gone too, or outlived SIGKILL.
	done   chan struct{}
	ended  chan struct{}
	colors palette
	env    []string
	// held is the lock of the run, which its commands hold too, as glus.sh's did: when glus dies, an emerge that
	// goes on keeps another run from starting.
	held     []*os.File
	logs     string
	step     string
	lastLog  string
	commands []commandRecord
	mu       sync.Mutex
	active   int
	stopped  bool
	quiet    bool
	debug    bool
	dryRun   bool
	pretend  bool
}

func newRunner(out, errOut io.Writer, env []string) *runner {
	return &runner{
		out: out, errOut: errOut, done: make(chan struct{}), ended: make(chan struct{}),
		colors: palette{reset: "", red: "", green: "", yellow: ""}, env: env, commands: nil, logs: "", step: "",
		lastLog: "", mu: sync.Mutex{}, active: 0, stopped: false, quiet: false, debug: false, dryRun: false,
		pretend: false, held: nil,
	}
}

func (r *runner) info(text string) {
	r.infoTo(r.out, text)
}

// infoTo writes a message where a command's output goes. The messages of a cancelled run stop, as glus.sh's
// killed worker stopped writing; the end of the run writes again after resume.
func (r *runner) infoTo(out io.Writer, text string) {
	if !r.quiet && !r.isStopped() {
		say(out, r.tagged(r.colors.green, "INFO", text))
	}
}

func (r *runner) warn(text string) {
	r.complain(r.colors.yellow, "WARN", text)
}

func (r *runner) error(text string) {
	r.complain(r.colors.red, "ERROR", text)
}

// complain writes a problem, tagged with label in color, to the error output, unless the run was cancelled.
func (r *runner) complain(color, label, text string) {
	if !r.isStopped() {
		say(r.errOut, r.tagged(color, label, text))
	}
}

// tagged is the line of a message: text after label in color.
func (r *runner) tagged(color, label, text string) string {
	return r.colors.reset + "[" + color + label + r.colors.reset + "] " + text + "\n"
}

// pretendCommand runs args, a command that honors the pretend mode of the run itself, in pretend mode too.
func (r *runner) pretendCommand(args []string) int {
	return r.command(commandFlags{pretendSafe: true, discard: false}, args, nil)
}

// command runs args, or internal when it is set, as glus.sh's "command" did, and returns their exit status. A
// failure is reported; in a quiet run, or with discard, with the end of its output.
func (r *runner) command(flags commandFlags, args []string, internal func(io.Writer) int) int {
	if r.isStopped() {
		return refused
	}

	text := formatCommand(args)
	if r.onlyShows(text, flags.pretendSafe) {
		return 0
	}

	log, err := r.createLog(text)
	if err != nil {
		r.error("Unable to " + err.Error() + "; command was not executed")

		return refused
	}

	return r.logged(flags, args, internal, log)
}

// release runs args, which undo what the run did, as pretendCommand does, but also when a full disk takes no log for
// them: what a run leaves mounted stays so until somebody looks.
func (r *runner) release(args []string) int {
	if r.isStopped() {
		return refused
	}

	text := formatCommand(args)
	if r.onlyShows(text, true) {
		return 0
	}

	log, err := r.createLog(text)
	if err == nil {
		return r.logged(commandFlags{pretendSafe: true, discard: false}, args, nil, log)
	}

	r.warn("Unable to " + err.Error() + "; running the command without one")

	status := r.exec(args, nil, r.errOut, r.errOut)
	if status != 0 {
		r.error(fmt.Sprintf("Command failed (exit %d): %s", status, text))
	}

	return status
}

// onlyShows shows the command text, and tells whether the run stops there: it plans or debugs, or pretends and the
// command is not pretendSafe.
func (r *runner) onlyShows(text string, pretendSafe bool) bool {
	if r.dryRun {
		r.info("Plan command: " + text)

		return true
	}

	r.info(text)

	if r.pretend && !r.debug && !pretendSafe {
		r.info("Skipping command in pretend mode")

		return true
	}

	return r.debug
}

// createLog creates the log of the command text, and the file that describes it.
func (r *runner) createLog(text string) (*os.File, error) {
	log, err := os.CreateTemp(r.logs, commandLogPrefix+r.stepID()+"-*"+commandLogSuffix)
	if err != nil {
		return nil, fmt.Errorf("create a command log: %w", err)
	}

	err = appendFile(log.Name()+metaSuffix, "Step: "+r.stepID()+"\nCommand: "+text+"\nStatus: running\n")
	if err != nil {
		return nil, fmt.Errorf("record the command in its log: %w", errors.Join(err, log.Close()))
	}

	return log, nil
}

// logged runs args, or internal when it is set, with their output in log, which it closes.
func (r *runner) logged(flags commandFlags, args []string, internal func(io.Writer) int, log *os.File) int {
	defer func() {
		if log.Close() != nil {
			r.error("Unable to save command output")
		}
	}()

	r.setCurrentLog(log.Name())

	started := time.Now()

	status := r.capture(flags, args, internal, log)
	if r.isStopped() {
		// The run is being cancelled: as glus.sh's stopped worker, the command leaves its log unfinished.
		return status
	}

	r.finish(log.Name(), args, status, int(time.Since(started).Seconds()))
	r.reportFailure(flags, status, formatCommand(args), log.Name())

	return status
}

func (r *runner) setCurrentLog(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.lastLog = name
}

// currentLog is the log of the command that runs, or that ran last, for who watches it meanwhile.
func (r *runner) currentLog() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.lastLog
}

// activeProcess is the command that runs, or 0 when none does.
func (r *runner) activeProcess() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.active
}

// reportFailure tells that a command ended with status, unless that is 0; in a quiet run, or with discard, with the
// end of its log.
func (r *runner) reportFailure(flags commandFlags, status int, text, log string) {
	if status == 0 {
		return
	}

	r.error(fmt.Sprintf("Command failed (exit %d): %s", status, text))

	if r.quiet || flags.discard {
		r.tail(log)
	}
}

// capture runs a command with its output to log, and to the terminal too unless it is discarded or the run quiet.
func (r *runner) capture(flags commandFlags, args []string, internal func(io.Writer) int, log *os.File) int {
	if flags.discard || r.quiet {
		if internal != nil {
			return internal(log)
		}

		return r.exec(args, nil, log, log)
	}

	both := io.MultiWriter(r.out, log)
	if internal != nil {
		return internal(both)
	}

	return r.exec(args, nil, both, both)
}

// finish records how a command ended, in its .meta file and in commands.tsv.
func (r *runner) finish(log string, args []string, status, seconds int) {
	text := formatCommand(args)
	label := commandLabel(args)
	r.commands = append(r.commands, commandRecord{
		label: label, log: log, seconds: seconds, status: status, remote: args[0] == sshProgram, step: r.step,
	})

	err := errors.Join(
		appendFile(log+metaSuffix, fmt.Sprintf("Exit: %d\nDuration: %ds\n", status, seconds)),
		appendFile(filepath.Join(r.logs, commandsFile), fmt.Sprintf("%d\t%s\t%d\t%s\t%s\t%s\n", status,
			filepath.Base(log), seconds, r.stepID(), text, label)),
	)
	if err != nil {
		r.error("Unable to record the command: " + err.Error())
	}
}

// exec runs args and returns their exit status as a shell reports it. Output that cannot be written fails a
// command that succeeded, as a tee that fails does.
func (r *runner) exec(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	program, err := lookPath(args[0], searchPath(r.env))
	if err != nil {
		say(stderr, "glus: "+args[0]+": command not found\n")

		return notFound
	}

	group := new(syscall.SysProcAttr)
	group.Setpgid = true

	// Not exec.Command, which would look the program up in glus's own PATH; nor a context, whose cancellation
	// kills the command alone: stop ends its whole process group.
	cmd := &exec.Cmd{ //nolint:exhaustruct_v5 // The zero values of the other fields are exec's defaults.
		Path: program, Args: args, Env: r.env, Stdin: stdin, Stdout: stdout, Stderr: stderr, SysProcAttr: group,
		ExtraFiles: r.held,
	}

	pipes, err := r.start(cmd)
	if errors.Is(err, errCancelled) {
		return refused
	}

	if err != nil {
		say(stderr, "glus: "+err.Error()+"\n")

		if errors.Is(err, fs.ErrNotExist) {
			return notFound
		}

		return notExecutable
	}

	err = cmd.Wait()
	for _, item := range pipes {
		err = errors.Join(err, item.wait(r.ended))
	}

	r.mu.Lock()
	r.active = 0
	r.mu.Unlock()

	status := exitStatus(cmd.ProcessState)
	if _, exited := errors.AsType[*exec.ExitError](err); err != nil && !exited && status == 0 {
		r.error("Unable to save command output")

		return refused
	}

	return status
}

// start starts cmd unless the run is cancelled, and makes it the command that a cancellation stops. It returns the
// pipes that carry its output.
func (r *runner) start(cmd *exec.Cmd) ([]*pipe, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.stopped {
		return nil, errCancelled
	}

	pipes, err := connect(cmd)
	if err == nil {
		err = cmd.Start()
	}

	if err != nil {
		for _, item := range pipes {
			err = errors.Join(err, item.writer.Close(), item.reader.Close())
		}

		return nil, fmt.Errorf("run %s: %w", cmd.Args[0], err)
	}

	r.active = cmd.Process.Pid

	for _, item := range pipes {
		go item.carry()
	}

	return pipes, nil
}

// output runs args and returns what they write, without the trailing newlines, as $(…) does; stderr gets their
// errors.
func (r *runner) output(args []string, stderr io.Writer) (string, int) {
	var out bytes.Buffer

	status := r.exec(args, nil, &out, stderr)

	return strings.TrimRight(out.String(), "\n"), status
}

// quietly runs program with args, with their output thrown away, and tells whether they succeeded.
func (r *runner) quietly(program string, args ...string) bool {
	return r.exec(slices.Concat([]string{program}, args), nil, io.Discard, io.Discard) == 0
}

// stop cancels the run: no command starts any more, and the one that runs gets SIGTERM with the processes it
// started, then SIGKILL after grace. What left their process group goes on, but no command waits for its output.
func (r *runner) stop(grace time.Duration) {
	defer close(r.ended)

	r.mu.Lock()
	r.stopped = true
	group := r.active
	r.mu.Unlock()
	close(r.done)

	if group == 0 {
		return
	}

	signalGroup(group, syscall.SIGTERM)

	for deadline := time.Now().Add(grace); time.Now().Before(deadline) && signalGroup(group, 0); {
		time.Sleep(pollInterval)
	}

	signalGroup(group, syscall.SIGKILL)
}

// resume lets the commands of the end of a cancelled run start: unmounts and notifications. The terminal may be gone,
// as SIGHUP tells, and the output that it cannot take does not end them.
func (r *runner) resume() {
	r.mu.Lock()
	r.stopped = false
	r.mu.Unlock()

	r.out, r.errOut = lossy{out: r.out}, lossy{out: r.errOut}
}

// lossy writes to out, and loses what cannot be written.
type lossy struct {
	out io.Writer
}

func (l lossy) Write(text []byte) (int, error) {
	say(l.out, string(text))

	return len(text), nil
}

func (r *runner) isStopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.stopped
}

// sleep waits, and reports false when the run is cancelled meanwhile.
func (r *runner) sleep(duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true
	case <-r.done:
		return false
	}
}

func (r *runner) stepID() string {
	return cmp.Or(r.step, standalone)
}

// tail writes the last lines of a failed command's log on standard error.
func (r *runner) tail(name string) {
	content, err := os.ReadFile(name) //nolint:gosec // A log of this run.
	if err != nil {
		return
	}

	lines := strings.SplitAfter(string(content), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	say(r.errOut, strings.Join(lines[max(len(lines)-tailLines, 0):], ""))
}

// exitStatus is the status a shell reports for a process that ended as state tells: 128 plus the signal that
// ended it.
func exitStatus(state *os.ProcessState) int {
	if state == nil {
		return refused
	}

	wait, isWait := state.Sys().(syscall.WaitStatus)
	if isWait && wait.Signaled() {
		return signalBase + int(wait.Signal())
	}

	return state.ExitCode()
}

// signalGroup sends sig to a process group and tells whether it has members.
func signalGroup(group int, sig syscall.Signal) bool {
	return syscall.Kill(-group, sig) == nil
}

// appendLog appends text to the file name of the run logs, and reports when it cannot record what: a step, a retry
// or a notification. A run without logs records nothing.
func (r *runner) appendLog(name, text, what string) {
	if r.logs == "" {
		return
	}

	err := appendFile(filepath.Join(r.logs, name), text)
	if err != nil {
		r.error("Unable to record the " + what + ": " + err.Error())
	}
}

// appendFile adds text to the end of a log file.
func appendFile(name, text string) error {
	file, err := openLog(name)
	if err != nil {
		return err
	}

	_, err = file.WriteString(text)

	return errors.Join(err, file.Close())
}

// openLog opens a log file to write at its end, and creates it when it does not exist.
func openLog(name string) (*os.File, error) {
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, logMode) //nolint:gosec // A log file.
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}

	return file, nil
}

// say writes text, as echo does: a message that cannot be written is lost.
func say(writer io.Writer, text string) {
	cli.Write(writer, text, cli.ExitOK)
}
