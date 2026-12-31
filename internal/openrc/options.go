package openrc

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// option is an option of a program: its long name, and whether it takes a value.
type option struct {
	name  string
	value bool
}

// The options of each program, LETTER:NAME or NAME alone, with "=" when it takes a value. One that is not here, such
// as --capabilities, does what a unit written by glus would not.
const (
	bothOptions = `0:stdin= 1:stdout= 2:stderr= C:nocolor G:stop-group I:ionice= K:stop N:nicelevel= R:retry= S:start
		d:chdir= e:env= g:group= k:umask= p:pidfile= q:quiet r:chroot= s:signal= u:user= v:verbose no-new-privs notify=
		oom-score-adj= stdout-logger= stderr-logger=`
	startStopOptions = bothOptions + ` P:progress a:startas= b:background i:interpreted m:make-pidfile n:name= o:oknodo
		w:wait= x:exec=`
	superviseOptions = bothOptions + ` D:respawn-delay= P:respawn-period= m:respawn-max= respawn-delay-cap=
		respawn-delay-step=`
	checkpathOptions = `d:directory f:file m:mode= o:owner= q:quiet v:verbose`
)

// optionsOf are the options of program, by their letter and by their name.
func optionsOf(program string) map[string]option {
	list := map[string]string{startStop: startStopOptions, supervise: superviseOptions, checkpath: checkpathOptions}
	result := map[string]option{}

	for word := range strings.FieldsSeq(list[program]) {
		letter, name, found := strings.Cut(word, ":")
		if !found {
			name = letter
		}

		name, value := strings.CutSuffix(name, "=")
		result[letter], result[name] = option{name: name, value: value}, option{name: name, value: value}
	}

	if program == startStop {
		// The old name of --user.
		result["c"], result["chuid"] = result["u"], result["u"]
	}

	return result
}

// invocation is a program with its options by their long name, and what follows them.
type invocation struct {
	options  map[string]string
	variable map[string]string
	operands []string
}

// parse reads the arguments of call as getopt does: options go on after an operand, until "--".
func parse(call []string) (*invocation, error) {
	program := path.Base(call[0])
	known := optionsOf(program)
	result := &invocation{options: map[string]string{}, variable: map[string]string{}, operands: nil}

	for args := call[1:]; len(args) > 0; {
		word := args[0]
		args = args[1:]

		if word == "--" {
			result.operands = append(result.operands, args...)

			break
		}

		if len(word) < len("-x") || word[0] != '-' {
			result.operands = append(result.operands, word)

			continue
		}

		rest, err := result.option(program, word, args, known)
		if err != nil {
			return nil, err
		}

		args = rest
	}

	return result, nil
}

// option reads the options of word, and returns args without the value that they took.
func (i *invocation) option(program, word string, args []string, known map[string]option) ([]string, error) {
	long, isLong := strings.CutPrefix(word, "--")
	name, value, joined := strings.Cut(long, "=")

	if !isLong {
		name, value = word[1:2], word[2:]
		joined = value != ""
	}

	item, found := known[name]

	switch {
	case !found:
		return nil, scriptError("runs " + program + " with " + strings.TrimSuffix(word, "="+value))
	case !item.value && !isLong && joined:
		// The rest of the word are more letters.
		i.options[item.name] = item.name

		return i.option(program, "-"+value, args, known)
	case !item.value:
		i.options[item.name] = item.name

		return args, nil
	case !joined && len(args) == 0:
		return nil, scriptError("gives no value to " + word + " of " + program)
	case !joined:
		value, args = args[0], args[1:]
	}

	if item.name == "env" {
		key, content, _ := strings.Cut(value, "=")
		i.variable[key] = content
	} else {
		i.options[item.name] = value
	}

	return args, nil
}

// daemonize tells whether the program of call is one of those that start a daemon.
func daemonize(call []string) bool {
	return slices.Contains([]string{startStop, supervise}, path.Base(call[0]))
}

// starting takes what the script runs to start the daemon: commands, and then the daemon itself.
func (d *Daemon) starting(calls [][]string) error {
	for index, call := range calls {
		if !daemonize(call) {
			d.Prepare = append(d.Prepare, Command{Args: call, Ignored: false})

			continue
		}

		if index < len(calls)-1 {
			return scriptError("runs " + calls[index+1][0] + " after its daemon")
		}

		return d.start(call)
	}

	return scriptError("starts no daemon")
}

// start takes the call that starts the daemon.
func (d *Daemon) start(call []string) error {
	run, err := parse(call)
	if err != nil {
		return err
	}

	for _, name := range []string{"stop", "signal"} {
		if _, found := run.options[name]; found {
			return scriptError("starts no daemon")
		}
	}

	operands := run.operands

	if path.Base(call[0]) == supervise {
		// The first one is the name of the service.
		operands = operands[min(1, len(operands)):]
		d.Supervised = true
	} else {
		_, background := run.options["background"]
		d.Forks = !background

		for _, name := range []string{"exec", "startas"} {
			if value := run.options[name]; value != "" {
				d.Command = []string{value}
			}
		}
	}

	d.Command = append(d.Command, operands...)
	if len(d.Command) == 0 {
		return scriptError("starts no daemon")
	}

	d.Options = run.options
	maps.Copy(d.Environment, run.variable)

	return nil
}

// stopping takes how the script stops the daemon.
func (d *Daemon) stopping(calls [][]string) error {
	for _, call := range calls {
		if !daemonize(call) {
			return scriptError("runs " + call[0] + " to stop")
		}

		run, err := parse(call)
		if err != nil {
			return err
		}

		for _, name := range []string{"retry", "signal"} {
			if value := run.options[name]; value != "" {
				d.Options[name] = value
			}
		}
	}

	return nil
}

// expanded puts the programs that everyone has in place of checkpath, which only the scripts of OpenRC find.
func expanded(list []Command) ([]Command, error) {
	var result []Command

	for _, command := range list {
		if path.Base(command.Args[0]) != checkpath {
			result = append(result, command)

			continue
		}

		run, err := parse(command.Args)
		if err != nil {
			return nil, err
		}

		if len(run.operands) == 0 {
			return nil, scriptError("gives no path to checkpath")
		}

		for _, words := range made(run) {
			result = append(result, Command{Args: append(words, run.operands...), Ignored: command.Ignored})
		}
	}

	return result, nil
}

// made are the commands that do to its paths what the call of checkpath does.
func made(run *invocation) [][]string {
	mode, owner := run.options["mode"], run.options["owner"]
	_, isDir := run.options["directory"]

	var list [][]string

	switch {
	case !isDir:
		list = append(list, []string{"touch"})
	case mode == "":
		list = append(list, []string{"mkdir", "-p"})
	default:
		list = append(list, []string{"install", "-d", "-m", mode})
	}

	if owner != "" {
		// Without a group, checkpath takes that of the user, as chown does after a colon.
		if !strings.Contains(owner, ":") {
			owner += ":"
		}

		list = append(list, []string{"chown", owner})
	}

	if !isDir && mode != "" {
		list = append(list, []string{"chmod", mode})
	}

	return list
}

// reloading notes the signal that the last program of calls sends to the daemon. What runs before has to be a check
// that the start makes too, as the one of its settings.
func (d *Daemon) reloading(calls [][]string) {
	last := len(calls) - 1
	if last < 0 || !daemonize(calls[last]) {
		return
	}

	for _, call := range calls[:last] {
		if !slices.ContainsFunc(d.Prepare, func(command Command) bool {
			return !command.Ignored && slices.Equal(command.Args, call)
		}) {
			return
		}
	}

	run, err := parse(calls[last])
	if err != nil {
		return
	}

	d.Reload, d.Checks = run.options["signal"], calls[:last]
}
