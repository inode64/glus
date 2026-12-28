// Package openrc reads how a script of OpenRC starts its daemon. It follows the script and its settings with an
// interpreter of the shell that runs no program and writes no file: it only notes what they would run.
package openrc

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
)

const (
	// limit bounds how long a script is followed: one that waits for something would never end.
	limit = 5 * time.Second
	// scriptLimit bounds how much of a script is read.
	scriptLimit = 1 << 20
	// startSteps and stopSteps are what openrc-run runs to start and to stop the service.
	startSteps = "start_pre && start && start_post"
	stopSteps  = "stop_pre && stop && stop_post"
	supervise  = "supervise-daemon"
	startStop  = "start-stop-daemon"
	checkpath  = "checkpath"
)

// interpreter matches the first line of the scripts of OpenRC, some with its old name.
var interpreter = regexp.MustCompile(`^#!.*/(openrc-run|runscript)\b`)

// Command is a program that a script runs before its daemon, with its arguments.
type Command struct {
	Args []string
	// Ignored tells that the script goes on when the program fails.
	Ignored bool
}

// Daemon is how a script starts and stops its daemon.
type Daemon struct {
	// Environment are the variables that the script and its settings export, and Variables the others, which only
	// Settings tells.
	Environment, Variables map[string]string
	// Options are those of start-stop-daemon or supervise-daemon with a value, by their long name, such as chdir.
	Options map[string]string
	// Description tells what the service is.
	Description string
	// Reload is the signal that reloads the daemon, or empty, and Checks are the commands of Prepare that have to end
	// well before it.
	Reload string
	Checks [][]string
	// Private is the file of its settings that not everyone may read, or empty.
	Private string
	// Command is the program of the daemon with its arguments.
	Command []string
	// Prepare are the commands to run before it, as root.
	Prepare []Command
	// Limits are the arguments of ulimit, an option and its value each.
	Limits [][2]string
	// Supervised tells that OpenRC starts the daemon again whenever it ends, and Forks that the daemon leaves the
	// foreground by itself.
	Supervised, Forks bool
}

// scriptError tells why a script cannot be followed, as what it does.
type scriptError string

func (e scriptError) Error() string { return string(e) }

// functions are what openrc-run gives to the scripts and that depends on their variables. The options are those that
// OpenRC 0.64 passes, and eval reads the quotes that the settings hold, as there.
const functions = `
yesno() {
	local value="$1"
	case "$value" in
		[Yy][Ee][Ss]|[Tt][Rr][Uu][Ee]|[Oo][Nn]|1|[Nn][Oo]|[Ff][Aa][Ll][Ss][Ee]|[Oo][Ff][Ff]|0|"") ;;
		*) eval value=\$$1 ;;
	esac
	case "$value" in
		[Yy][Ee][Ss]|[Tt][Rr][Uu][Ee]|[Oo][Nn]|1) return 0 ;;
	esac
	return 1
}
default_start() {
	[ -n "$command" ] || return 0
	local program="start-stop-daemon --start --exec $command" last="$command_args_background"
	local options="${procname:+--name $procname} $start_stop_daemon_args"
	case "$supervisor" in
		""|start-stop-daemon)
			yesno "$command_background" && options="--background --make-pidfile $options" ;;
		supervise-daemon)
			program="supervise-daemon $RC_SVCNAME --start" last="$command_args_foreground"
			retry="${retry:-${stopsig:+$stopsig/5}}"
			options="${retry:+--retry $retry} ${respawn_delay:+--respawn-delay $respawn_delay}
				${respawn_max:+--respawn-max $respawn_max} ${respawn_period:+--respawn-period $respawn_period}
				${healthcheck_delay:+--healthcheck-delay $healthcheck_delay}
				${healthcheck_timer:+--healthcheck-timer $healthcheck_timer}
				${supervise_daemon_args-$start_stop_daemon_args} $command" ;;
		*)
			"$supervisor" ;;
	esac
	options="${chroot:+--chroot $chroot} ${directory:+--chdir $directory} ${input_file:+--stdin $input_file}
		${output_log:+--stdout $output_log} ${error_log:+--stderr $error_log}
		${capabilities:+--capabilities $capabilities} ${secbits:+--secbits $secbits}
		${no_new_privs:+--no-new-privs} ${pidfile:+--pidfile $pidfile} ${command_user:+--user $command_user}
		${umask:+--umask $umask} ${notify:+--notify $notify} $options"
	eval $program $options -- $command_args $last
}
start_pre() { :; }
start() { default_start; }
start_post() { :; }
default_stop() {
	[ "$supervisor" = supervise-daemon ] ||
		start-stop-daemon --stop ${retry:+--retry} $retry ${stopsig:+--signal} $stopsig
}
stop_pre() { :; }
stop() { default_stop; }
stop_post() { :; }
`

// load reads the settings and the script in the order of openrc-run.
const load = `
for _file in /etc/rc.conf /etc/rc.conf.d/*.conf "/etc/conf.d/${RC_SVCNAME%%.*}" "/etc/conf.d/$RC_SVCNAME" \
	"$RC_SERVICE"; do
	case "$_file" in /etc/conf.d/*) [ ! -e "$_file.$RC_RUNLEVEL" ] || _file="$_file.$RC_RUNLEVEL" ;; esac
	[ "$_file" = "$_last" ] || [ ! -f "$_file" ] || . "$_file" || exit 1
	_last="$_file"
done
`

// Read follows the script of the service called name, or tells why it cannot.
func Read(ctx context.Context, root *fsroot.Root, name string) (*Daemon, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	script := path.Join(initsys.Scripts, name)

	err := followable(root, script)
	if err != nil {
		return nil, err
	}

	follower, runner, err := open(ctx, root, name, script)
	if err != nil {
		return nil, err
	}

	return follower.daemon(ctx, runner)
}

// Settings follows only the settings of the service called name, in rc.conf and in /etc/conf.d, and tells what they
// give to its daemon whatever its script does.
func Settings(ctx context.Context, root *fsroot.Root, name string) (*Daemon, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	follower, runner, err := open(ctx, root, name, "")
	if err != nil {
		return nil, err
	}

	result := empty()
	follower.settle(runner, exported(maps.All(runner.Vars)), result)

	result.Variables = map[string]string{}

	for variable, value := range runner.Vars {
		if !value.Exported {
			result.Variables[variable] = value.String()
		}
	}

	return result, nil
}

// open starts an interpreter for the service called name, with the variables of its settings and of its script, if
// it has one.
func open(ctx context.Context, root *fsroot.Root, name, script string) (*follower, *interp.Runner, error) {
	result := &follower{
		root: root, umask: "", private: "", complaint: "", refused: "", calls: nil, exports: nil, limits: nil,
		failing: 0,
	}

	runner, err := result.runner(name, script)
	if err != nil {
		return nil, nil, err
	}

	_, err = result.run(ctx, runner, functions)
	if err != nil {
		return nil, nil, err
	}

	calls, err := result.run(ctx, runner, load)

	switch {
	case err != nil:
		return nil, nil, err
	case len(calls) > 0:
		return nil, nil, scriptError("runs " + calls[0][0] + " to set its variables")
	}

	return result, runner, nil
}

// empty is a daemon that nothing is known of.
func empty() *Daemon {
	return &Daemon{
		Environment: map[string]string{}, Variables: nil, Options: map[string]string{}, Description: "", Reload: "",
		Checks: nil, Private: "", Command: nil, Prepare: nil, Limits: nil, Supervised: false, Forks: false,
	}
}

// followable refuses what openrc-run does not run, and the scripts that leave something running behind.
func followable(root *fsroot.Root, script string) error {
	content, err := root.ReadFileLimit(script, scriptLimit)
	if err != nil {
		return scriptError("cannot be read: " + err.Error())
	}

	first, _, _ := strings.Cut(string(content), "\n")
	if !interpreter.MatchString(first) {
		return scriptError("is not one of OpenRC")
	}

	file, err := syntax.NewParser().Parse(bytes.NewReader(content), script)
	if err != nil {
		return scriptError("cannot be read: " + err.Error())
	}

	background := false

	syntax.Walk(file, func(node syntax.Node) bool {
		statement, isStatement := node.(*syntax.Stmt)
		background = background || isStatement && (statement.Background || statement.Coprocess)

		return true
	})

	if background {
		return scriptError("runs something in the background")
	}

	return nil
}

// runner is the interpreter for the service called name.
func (f *follower) runner(name, script string) (*interp.Runner, error) {
	runner, err := interp.New(
		interp.Env(expand.ListEnviron(
			"PATH="+base()["PATH"], "HOME="+base()["HOME"], "RC_SVCNAME="+name, "SVCNAME="+name, "RC_SERVICE="+script,
			"RC_RUNLEVEL=default", "RC_CMD=start", "RC_UNAME=Linux",
		)),
		interp.Dir("/"),
		interp.StdIO(nil, silence{}, silence{}),
		interp.CallHandler(f.call),
		interp.ExecHandlers(func(interp.ExecHandlerFunc) interp.ExecHandlerFunc { return f.exec }),
		interp.OpenHandler(f.open),
		interp.StatHandler(f.stat),
		interp.AccessHandler(f.access),
		interp.ReadDirHandler2(f.readDir),
		interp.ProcSubstHandler(func(context.Context, syntax.ProcOperator) (*interp.ProcSubstFile, error) {
			return nil, f.refuse("substitutes a process")
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("follow the script: %w", err)
	}

	return runner, nil
}

// run runs text, and returns the programs that it would have run.
func (f *follower) run(ctx context.Context, runner *interp.Runner, text string) ([][]string, error) {
	file, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil {
		return [][]string{}, fmt.Errorf("follow the script: %w", err)
	}

	f.calls, f.exports, f.refused = [][]string{}, nil, ""

	if text != load {
		// Each step begins with the umask of the settings, and not with that of the step before it.
		defer func(umask string) { f.umask = umask }(f.umask)
	}

	func() {
		// The interpreter panics with some tests that a shell only complains of.
		defer func() {
			if recover() != nil {
				f.refused = "has a test that cannot be followed"
			}
		}()

		err = runner.Run(ctx, file)
	}()

	switch {
	// The interpreter goes on after some errors, such as one of a program that gives the value of an export.
	case f.refused != "":
		return f.calls, f.refused
	case err == nil:
		return f.calls, nil
	case ctx.Err() != nil:
		return f.calls, scriptError("does not end by itself")
	default:
		return f.calls, scriptError("fails: " + cmp.Or(f.complaint, err.Error()))
	}
}

// daemon follows what the script does to start and to stop.
func (f *follower) daemon(ctx context.Context, runner *interp.Runner) (*Daemon, error) {
	result := empty()
	before := runner.Subshell()

	calls, err := f.run(ctx, runner, startSteps)
	if err != nil {
		return nil, err
	}

	err = result.starting(calls)
	if err != nil {
		return nil, err
	}

	given, err := variables(result.Prepare, f.exports)
	if err != nil {
		return nil, err
	}

	for index := range result.Prepare {
		result.Prepare[index].Ignored, err = f.ignores(ctx, before.Subshell(), calls, index)
		if err != nil {
			return nil, err
		}
	}

	result.Prepare, err = expanded(result.Prepare)
	if err != nil {
		return nil, err
	}

	stopping, err := f.run(ctx, before.Subshell(), stopSteps)
	if err != nil {
		return nil, err
	}

	err = result.stopping(stopping)
	if err != nil {
		return nil, err
	}

	// What a reload runs matters only when it is a signal to the daemon.
	if runner.Funcs["reload"] != nil {
		calls, err = f.run(ctx, before.Subshell(), "reload")
		if err == nil {
			result.reloading(calls)
		}
	}

	f.settle(runner, given, result)

	return result, nil
}

// variables are those of the daemon, the last of the programs that get exports. A unit gives them to its commands
// too, and none to one of them alone.
func variables(commands []Command, exports []map[string]string) (map[string]string, error) {
	given := exports[len(exports)-1]

	for index, command := range commands {
		for name, value := range exports[index] {
			other, found := given[name]
			if path.IsAbs(command.Args[0]) && !reserved(name) && (!found || other != value) {
				return nil, scriptError("gives " + name + " to " + command.Args[0] + " alone")
			}
		}
	}

	return given, nil
}

// ignores tells whether the script goes on all the same when the call at index fails. One that does something else
// then cannot be followed.
func (f *follower) ignores(ctx context.Context, runner *interp.Runner, calls [][]string, index int) (bool, error) {
	f.failing = index + 1
	others, err := f.run(ctx, runner, startSteps)
	f.failing = 0

	switch {
	case f.refused != "":
		return false, f.refused
	case err != nil && len(others) < len(calls):
		return false, nil
	case err == nil && slices.EqualFunc(others, calls, slices.Equal):
		return true, nil
	default:
		return false, scriptError("depends on what " + calls[index][0] + " returns")
	}
}

// settle adds what the variables of the script tell, and those that it gives to the daemon.
func (f *follower) settle(runner *interp.Runner, given map[string]string, result *Daemon) {
	initial := base()

	for name, value := range given {
		if before, found := initial[name]; !reserved(name) && (!found || before != value) {
			result.Environment[name] = value
		}
	}

	text := func(name string) string { return runner.Vars[name].String() }

	result.Description = strings.Join(strings.Fields(text("description")), " ")
	result.Private = f.private

	// start-stop-daemon takes these from its environment, and never the umask of the shell.
	for option, value := range map[string]string{
		"nicelevel": given["SSD_NICELEVEL"], "ionice": given["SSD_IONICELEVEL"],
		"oom-score-adj": given["SSD_OOM_SCORE_ADJ"],
	} {
		result.Options[option] = cmp.Or(result.Options[option], value)
	}

	for pair := range slices.Chunk(strings.Fields(cmp.Or(text("rc_ulimit"), text("RC_ULIMIT"))), len([2]string{})) {
		result.Limits = append(result.Limits, [2]string{pair[0], pair[len(pair)-1]})
	}

	result.Limits = append(result.Limits, f.limits...)

	maps.DeleteFunc(result.Options, func(_, value string) bool { return value == "" })
}

// base is the environment where a script starts, of which systemd gives its own to the daemon.
func base() map[string]string {
	return map[string]string{"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/"}
}

// reserved tells whether start-stop-daemon keeps the variable from the daemon, or the shell sets it.
func reserved(name string) bool {
	return strings.HasPrefix(name, "RC_") || strings.HasPrefix(name, "SSD_") || strings.HasPrefix(name, "EINFO_") ||
		slices.Contains([]string{"SVCNAME", "PWD", "OLDPWD", "SHLVL"}, name)
}
