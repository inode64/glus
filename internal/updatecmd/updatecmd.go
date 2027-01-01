// Package updatecmd implements "glus update", the maintenance run: it syncs Portage, updates Portage and the
// chosen sets, rebuilds what toolchain, Perl and library changes break, and cleans up, as glus.sh did. "glus sync",
// "glus clean" and "glus maintain" run parts of it, with its lock, mounts, hooks, logs and notifications.
package updatecmd

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/buildinfo"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

// Colors of the messages, as bold ANSI colors.
const (
	colorReset  = "\x1b[0m"
	colorRed    = "\x1b[1;31m"
	colorGreen  = "\x1b[1;32m"
	colorYellow = "\x1b[1;33m"
)

// The commands that run as glus update runs.
const (
	updateCommand   = "update"
	syncCommand     = "sync"
	cleanCommand    = "clean"
	maintainCommand = "maintain"
	// clientsCommand installs the binary packages of this system on its clients.
	clientsCommand = "clients"
	// webappsCommand is glus webapps, which reads its check from glus.yml.
	webappsCommand = "webapps"
)

// Run runs the command "glus update", "glus sync", "glus clean" or "glus maintain" with args, the arguments after
// its name, and returns the exit status. SIGINT, SIGTERM and SIGHUP cancel the run: the command that runs is
// stopped, and the run still unmounts, records and reports what it did.
func Run(ctx context.Context, command string, args []string, stdout, stderr io.Writer) int {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	defer signal.Stop(signals)

	sys := defaultSystem()
	if tui.IsTerminal(stdout) {
		sys.show = screen(ctx, tui.Opener())
	}

	return run(ctx, command, args, os.Environ(), stdout, stderr, signals, sys)
}

// screen shows full-screen lists on the terminal that open gives.
func screen(ctx context.Context, open func() (tui.Console, error)) func(list tui.Model) error {
	return func(list tui.Model) error {
		term, err := open()
		if err != nil {
			return err
		}

		return tui.Session(ctx, list, term)
	}
}

// run is Run with the environment, the signals and the system as arguments, for tests.
func run(ctx context.Context, command string, args, env []string, stdout, stderr io.Writer,
	signals <-chan os.Signal, sys *system,
) int {
	set, env, status := configure(command, args, env, stdout, stderr, sys)
	if set == nil {
		return status
	}

	job := newJob(set, sys, newRunner(stdout, stderr, env), stdout)
	defer job.unlock()

	if set.dryRun || set.debug == yes {
		// A plan changes nothing: it keeps no logs and sends nothing.
		status = job.supervise(signals, func() int {
			prepared := job.prepare()
			if prepared != 0 {
				return prepared
			}

			return job.execute()
		})
		job.releaseMounts()

		return status
	}

	status = job.initialize()
	if status != 0 {
		return status
	}

	job.startCheck(ctx)

	status = job.supervise(signals, job.work)

	// The end of the run is reported after a signal too.
	return job.finalize(context.WithoutCancel(ctx), status)
}

// configure reads glus.yml, the environment and args into validated settings for command, and returns them with
// the environment of the run's commands. Without settings, the run is over with the status returned: help, the
// version or a mistake.
func configure(command string, args, env []string, stdout, stderr io.Writer, sys *system) (*settings, []string, int) {
	// Children read their messages in English, and glus.sh's quoting was that of the C locale.
	env = setenv(env, "LC_ALL", "C")

	vars := variables(env)
	debian := sys.release.Family == distro.Debian
	warn := func(text string) { say(stderr, "[WARN] "+text+"\n") }

	conf, file, err := loadConf(sys.confDir(vars), vars, warn)
	if err != nil {
		return nil, nil, cli.Write(stderr, "[ERROR] "+strings.ReplaceAll(err.Error(), "\n", "\n[ERROR] ")+"\n",
			cli.ExitUsage)
	}

	if debian {
		ignoreGentooSettings(conf, file, warn)
	}

	maps.Copy(vars, conf)
	env = configuredEnvironment(env, conf)

	set := newSettings(vars)
	set.debian = debian
	set.restrict(command)

	err = set.parse(args)
	if err != nil {
		return nil, nil, parseFailure(err, set, file, stdout, stderr)
	}

	if set.dryRun {
		set.enableDryRun()
	}

	search := searchPath(env)

	problems := set.validate(func(name string) bool { return commandExists(name, search) })
	if set.interactive == yes && !set.dryRun && sys.show == nil {
		problems = append(problems, "-i needs a terminal: nothing is built")
	}

	if len(problems) > 0 {
		return nil, nil, cli.Write(stderr, "[ERROR] "+strings.Join(problems, "\n[ERROR] ")+"\n", cli.ExitUsage)
	}

	return set, env, cli.ExitOK
}

// newJob sets up a run from validated settings.
func newJob(set *settings, sys *system, runner *runner, stdout io.Writer) *job {
	job := &job{
		started: time.Now(), activeStarted: time.Time{}, run: runner, set: set, sys: sys, lock: nil, check: nil,
		syncWord: set.sync, skipped: "", syncSkip: "", plan: nil, records: nil, baseArgs: []string{cli.NoAsk},
		excludeArgs: nil, emergeOpts: nil, binaryArgs: nil, pretendArgs: nil, emaintArgs: []string{"--fix"},
		packageArgs: fields(set.packages), theirs: nil, mounted: nil, clientMounts: nil, cutMount: nil,
		unmountFailed: nil, active: -1, clientsRead: false, notes: nil, elogPath: "", elogFile: nil, elogOffset: 0,
		newsBefore: nil, oomKilled: nil, oomRetried: false, retriedLogs: nil, skips: nil, leftOut: nil, unbuilt: nil,
		clientsFailed: nil, clientsLeft: nil, signalled: false,
	}

	_, noColor := set.vars["NO_COLOR"]
	if set.color == yes || set.color == auto && !noColor && tui.IsTerminal(stdout) {
		runner.colors = palette{reset: colorReset, red: colorRed, green: colorGreen, yellow: colorYellow}
	} else {
		job.baseArgs = append(job.baseArgs, "--color", "n")
		// emaint sync, the helpers of Gentoo and the build tools do not get emerge's option.
		runner.env = setenv(setenv(runner.env, "NOCOLOR", yes), "NO_COLOR", "1")
	}

	runner.quiet, runner.debug, runner.dryRun = set.quiet == yes, set.debug == yes, set.dryRun
	runner.pretend = set.pretend == yes

	if set.dryRun {
		runner.info("Dry-run: planned commands will not be executed")
	}

	if runner.pretend {
		job.pretendArgs, job.emaintArgs = []string{"-p"}, []string{"--check"}
	}

	job.excludeArgs = excludeOptions(fields(set.exclude))

	job.emergeOpts = fields(set.vars["EMERGE_OPTS"])
	if set.deep == yes {
		job.emergeOpts = append(job.emergeOpts, deepOption)
	}

	if set.withBdeps != "" {
		job.emergeOpts = append(job.emergeOpts, "--with-bdeps="+set.withBdeps)
	}

	if set.debian {
		runner.env = aptEnvironment(runner.env)
	}

	return job
}

// excludeOptions are the options that make emerge leave atoms alone.
func excludeOptions(atoms []string) []string {
	options := make([]string, 0, len(atoms))
	for _, atom := range atoms {
		options = append(options, "--exclude="+atom)
	}

	return options
}

// prepare mounts the shared trees, which the automatic modes need, resolves them and plans the run.
func (j *job) prepare() int {
	if j.set.debian {
		j.planApt()

		return 0
	}

	status := j.mountPortage()
	if status != 0 {
		return status
	}

	j.resolveBinary()

	if !j.resolveSync() {
		return refused
	}

	j.buildPlan()

	return 0
}

// work is the run proper, once its logs are ready.
func (j *job) work() int {
	// apt keeps no messages or news of its packages for the summary.
	if !j.set.debian {
		j.markMessages()
		j.markNews()
	}

	status := j.prepare()
	if status != 0 {
		return status
	}

	return j.execute()
}

// unlock releases the lock once the run is over, as the end of glus.sh's process did.
func (j *job) unlock() {
	if j.lock == nil {
		return
	}

	// The commands share the open lock, and a process that one left behind would keep it: unlocking releases it.
	err := errors.Join(syscall.Flock(int(j.lock.Fd()), syscall.LOCK_UN), j.lock.Close())
	if err != nil {
		j.run.warn("Unable to release the lock: " + err.Error())
	}

	j.lock, j.run.held = nil, nil
}

// supervise runs work, and stops it on a signal. It returns the exit status: 128 plus the signal for one.
func (j *job) supervise(signals <-chan os.Signal, work func() int) int {
	done := make(chan int, 1)

	go func() { done <- work() }()

	select {
	case status := <-done:
		return status
	case received := <-signals:
		j.run.stop(time.Duration(j.set.grace) * time.Second)
		<-done
		j.run.resume()

		j.signalled = true

		number, isSignal := received.(syscall.Signal)
		if !isSignal {
			number = syscall.SIGTERM
		}

		return signalBase + int(number)
	}
}

func parseFailure(err error, set *settings, confFile string, stdout, stderr io.Writer) int {
	switch {
	case errors.Is(err, errHelp):
		return cli.Write(stdout, set.help(confFile), cli.ExitOK)
	case errors.Is(err, errVersion):
		return cli.Write(stdout, buildinfo.Line()+"\n", cli.ExitOK)
	default:
		return cli.Write(stderr, err.Error()+"\nTry 'glus "+set.command+" --help' for more information\n",
			cli.ExitUsage)
	}
}

// commandExists tells whether a hook names a program that runs: a path that is executable, or a name in PATH.
func commandExists(name, search string) bool {
	if strings.Contains(name, "/") {
		return isRegular(name) && accessible(name, executable)
	}

	_, err := lookPath(name, search)

	return err == nil
}

// fields splits a list as the shell's "read -a" does, on blanks and newlines.
func fields(list string) []string {
	return strings.FieldsFunc(list, func(char rune) bool { return char == ' ' || char == '\t' || char == '\n' })
}

// etcDir is the directory that stands for /etc, where glus.yml and Portage's configuration are: ETCDIR, even empty
// when it is set, or /etc.
func etcDir(vars map[string]string) string {
	value, found := vars["ETCDIR"]
	if !found {
		return "/etc"
	}

	return value
}
