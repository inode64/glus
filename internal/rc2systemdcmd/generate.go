package rc2systemdcmd

import (
	"cmp"
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
)

const (
	// envSuffix ends the name of the file with the variables of a unit that not everyone may read.
	envSuffix = ".env"
	infinite  = "infinity"
	noLimit   = "unlimited"
	// respawnMax and respawnPeriod are what supervise-daemon takes without --respawn-max and --respawn-period.
	respawnMax    = "10"
	respawnPeriod = "12"
)

var (
	// plainWord matches a word that needs no quotes in a command line of systemd, once its "%" are doubled.
	plainWord = regexp.MustCompile(`^[\w@%+=:,./-]+$`)
	// octal matches the only form of a umask that systemd reads.
	octal = regexp.MustCompile(`^[0-7]{1,4}$`)
	// variableValue matches the value of a variable, in a unit or in the file of its variables.
	variableValue = regexp.MustCompile(`^((?:Environment=")?\w+=).+$`)
)

// unitError tells what the script of a service does that a unit cannot do.
type unitError string

func (e unitError) Error() string { return string(e) }

// generate gives the service the unit that glus writes from its script, or tells why it cannot.
func (s *system) generate(ctx context.Context, item *service) error {
	name := item.name + serviceSuffix
	if !unitName.MatchString(name) {
		return unitError("has a name that no unit can have")
	}

	_, target := unitFile(s.root, name)
	if target == masked {
		return unitError("has the name of a masked unit")
	}

	daemon, err := openrc.Read(ctx, s.root, item.name)
	if err != nil {
		return err
	}

	_, err = daemonLines(daemon)
	if err != nil {
		return err
	}

	item.daemon, item.kind = daemon, converted
	item.units = []unit{{name: name, file: path.Join(initsys.Units, name)}}

	return nil
}

// generated are the units that glus writes from the scripts of the services, with the files of their variables. It
// writes one of its own again when the script, its settings or the units that it names have changed.
func (s *system) generated() ([]setting, error) {
	var list []setting

	for _, item := range s.items {
		if item.daemon == nil {
			continue
		}

		lines, err := daemonLines(item.daemon)
		if err != nil {
			return list, err
		}

		script, file := path.Join(initsys.Scripts, item.name), item.units[0].file

		variables, secret := variableLines(item.daemon, file, script)
		list = append(list, secret...)

		list = append(list, setting{
			name: file, target: "", from: "starts what " + script + " starts", like: "",
			content: strings.Join(slices.Concat(
				[]string{
					written + ", from " + script + ". Without this line, glus leaves the file as it is.",
					"[Unit]",
					"Description=" + specifiers(cmp.Or(item.daemon.Description, item.name)),
				},
				item.order, restartLimits(item.daemon), []string{"", "[Service]"}, lines, variables,
				[]string{"", "[Install]", "WantedBy=" + multiUser},
			), "\n") + "\n",
		})
	}

	return slices.DeleteFunc(list, func(item setting) bool { return unitText(s.root, item.name) == item.content }), nil
}

// variableLines give the variables of the daemon to the unit of file, with the file to write when not everyone may
// read them: systemctl shows the variables of a unit to everyone, but only the name of their file.
func variableLines(daemon *openrc.Daemon, file, source string) ([]string, []setting) {
	if daemon.Private != "" && len(daemon.Environment) > 0 {
		return []string{"EnvironmentFile=" + file + envSuffix}, []setting{{
			name: file + envSuffix, content: variableFile(daemon.Environment), target: "",
			from: "the variables that " + source + " exports", like: daemon.Private,
		}}
	}

	lines := make([]string, 0, len(daemon.Environment))
	for _, name := range sortedKeys(daemon.Environment) {
		lines = append(lines, "Environment="+quoted(name+"="+daemon.Environment[name]))
	}

	return lines, nil
}

// exportsVariable tells whether the line of the setting gives a value to a variable, which may be a password.
func exportsVariable(item setting, line string) bool {
	return strings.HasPrefix(line, "Environment=") || strings.HasSuffix(item.name, envSuffix)
}

// daemonLines are the settings of [Service] that start and stop the daemon as OpenRC does.
func daemonLines(daemon *openrc.Daemon) ([]string, error) {
	options := daemon.Options

	switch {
	case options["chroot"] != "":
		return nil, unitError("changes the root of its daemon")
	case options["notify"] != "" && options["notify"] != "socket:ready":
		return nil, unitError("waits for its daemon with --notify " + options["notify"])
	}

	process, err := processLines(daemon)
	if err != nil {
		return nil, err
	}

	user, group, _ := strings.Cut(options["user"], ":")
	lines := []string{"Type=" + startType(daemon)}

	if _, made := options["make-pidfile"]; daemon.Forks && !made && options["pidfile"] != "" {
		lines = append(lines, "PIDFile="+specifiers(options["pidfile"]))
	}

	lines = slices.Concat(lines, given([][2]string{
		{"User=", user}, {"Group=", cmp.Or(options["group"], group)},
	}), process)

	if options["no-new-privs"] != "" {
		lines = append(lines, "NoNewPrivileges=yes")
	}

	return slices.Concat(lines, directoryLines(daemon), given([][2]string{
		{"StandardInput=file:", specifiers(options["stdin"])},
		{"StandardOutput=append:", specifiers(options["stdout"])},
		{"StandardError=append:", specifiers(options["stderr"])},
	}), commandLines(daemon, user), stopLines(options)), nil
}

// processLines are the umask, the priorities and the limits of the daemon.
func processLines(daemon *openrc.Daemon) ([]string, error) {
	umask := daemon.Options["umask"]
	if umask != "" && !octal.MatchString(umask) {
		return nil, unitError("sets the umask " + umask)
	}

	limits, err := limitLines(daemon.Limits)
	if err != nil {
		return nil, err
	}

	// The priority of the disk is a class and its data.
	class, data, _ := strings.Cut(daemon.Options["ionice"], ":")

	return append(given([][2]string{
		{"UMask=", umask},
		{"Nice=", daemon.Options["nicelevel"]},
		{"OOMScoreAdjust=", daemon.Options["oom-score-adj"]},
		{"IOSchedulingClass=", class},
		{"IOSchedulingPriority=", data},
	}), limits...), nil
}

// given are the settings of pairs that have a value.
func given(pairs [][2]string) []string {
	var lines []string

	for _, pair := range pairs {
		if pair[1] != "" {
			lines = append(lines, pair[0]+pair[1])
		}
	}

	return lines
}

// startType tells when systemd takes the daemon as started.
func startType(daemon *openrc.Daemon) string {
	switch {
	case daemon.Options["notify"] != "":
		return "notify"
	case daemon.Forks:
		return "forking"
	default:
		return "exec"
	}
}

// directoryLines set the directory where the daemon starts. The commands before it start there too, even the one
// that makes it.
func directoryLines(daemon *openrc.Daemon) []string {
	dir := daemon.Options["chdir"]
	if dir == "" {
		return nil
	}

	optional := ""
	if slices.ContainsFunc(daemon.Prepare, func(item openrc.Command) bool { return slices.Contains(item.Args, dir) }) {
		optional = "-"
	}

	return []string{"WorkingDirectory=" + optional + specifiers(dir)}
}

// commandLines are the commands of the service: as root what goes before the daemon, and the daemon as user.
func commandLines(daemon *openrc.Daemon, user string) []string {
	var lines []string

	for _, item := range daemon.Prepare {
		prefix := ""
		if item.Ignored {
			prefix = "-"
		}

		if user != "" && user != "root" {
			prefix += "+"
		}

		lines = append(lines, "ExecStartPre="+prefix+commandLine(item.Args))
	}

	lines = append(lines, "ExecStart="+commandLine(daemon.Command))

	if daemon.Reload != "" {
		for _, check := range daemon.Checks {
			lines = append(lines, "ExecReload="+commandLine(check))
		}

		lines = append(lines, "ExecReload=/bin/kill -"+strings.TrimPrefix(daemon.Reload, "SIG")+" $MAINPID")
	}

	if daemon.Supervised {
		// supervise-daemon starts it again whatever it returns.
		lines = append(lines, "Restart=always")
		lines = append(lines, given([][2]string{{"RestartSec=", daemon.Options["respawn-delay"]}})...)
	}

	return lines
}

// restartLimits are the settings of [Unit] that tell when systemd gives up on a daemon that keeps ending.
func restartLimits(daemon *openrc.Daemon) []string {
	if !daemon.Supervised {
		return nil
	}

	period := cmp.Or(daemon.Options["respawn-period"], respawnPeriod)

	most, err := strconv.Atoi(cmp.Or(daemon.Options["respawn-max"], respawnMax))
	if err != nil || most == 0 {
		return []string{"StartLimitIntervalSec=0"}
	}

	if period == "0" {
		period = infinite
	}

	// The first start counts for systemd, and not for supervise-daemon.
	return []string{"StartLimitIntervalSec=" + period, "StartLimitBurst=" + strconv.Itoa(most+1)}
}

// stopLines tell how systemd stops the daemon: with the first signal of --retry, or that of --signal, and SIGKILL
// once the times of --retry have passed.
func stopLines(options map[string]string) []string {
	const terminate = "TERM"

	var (
		signal  string
		seconds int
		endless bool
	)

	for step := range strings.SplitSeq(options["retry"], "/") {
		wait, err := strconv.Atoi(step)
		name := strings.TrimPrefix(strings.TrimPrefix(step, "-"), "SIG")

		switch {
		case err == nil:
			seconds += wait
		case step == "forever":
			endless = true
		case signal == "":
			signal = name
		}

		if name == "KILL" {
			break
		}
	}

	signal = cmp.Or(signal, strings.TrimPrefix(options["signal"], "SIG"))
	timeout := ""

	switch {
	case endless:
		timeout = infinite
	case seconds > 0:
		timeout = strconv.Itoa(seconds)
	}

	if signal == terminate || signal == "" {
		return given([][2]string{{"TimeoutStopSec=", timeout}})
	}

	return given([][2]string{{"KillSignal=SIG", signal}, {"TimeoutStopSec=", timeout}})
}

// limitLines are the limits of the daemon, from the options of ulimit and their values.
func limitLines(limits [][2]string) ([]string, error) {
	// The shell counts these in blocks of 1024 bytes, and systemd in bytes.
	const kilobytes = "K"

	names := map[string][2]string{
		"-d": {"DATA", kilobytes}, "-e": {"NICE", ""}, "-i": {"SIGPENDING", ""}, "-l": {"MEMLOCK", kilobytes},
		"-m": {"RSS", kilobytes}, "-n": {"NOFILE", ""}, "-q": {"MSGQUEUE", ""}, "-r": {"RTPRIO", ""},
		"-s": {"STACK", kilobytes}, "-t": {"CPU", ""}, "-u": {"NPROC", ""}, "-v": {"AS", kilobytes},
	}

	lines := make([]string, 0, len(limits))

	for _, limit := range limits {
		flag, value := limit[0], limit[1]
		name, known := names[flag]
		_, err := strconv.ParseUint(value, 10, 64)

		switch {
		case known && value == noLimit, flag == "-c" && value == noLimit:
			lines = append(lines, "Limit"+cmp.Or(name[0], "CORE")+"="+infinite)
		case known && err == nil:
			lines = append(lines, "Limit"+name[0]+"="+value+name[1])
		// The shells do not agree on the blocks of the size of a core.
		case flag == "-c" && value == "0":
			lines = append(lines, "LimitCORE=0")
		default:
			return nil, unitError("runs ulimit " + flag + " " + value)
		}
	}

	return lines, nil
}

// variableFile holds the variables as EnvironmentFile= reads them.
func variableFile(variables map[string]string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")

	lines := make([]string, 0, len(variables))
	for _, name := range sortedKeys(variables) {
		lines = append(lines, name+`="`+escape.Replace(variables[name])+"\"\n")
	}

	return strings.Join(lines, "")
}

// commandLine is the command line that gives systemd args as they are.
func commandLine(args []string) string {
	words := make([]string, 0, len(args))
	for _, word := range args {
		if plainWord.MatchString(word) {
			words = append(words, specifiers(word))
		} else {
			words = append(words, quoted(strings.ReplaceAll(word, "$", "$$")))
		}
	}

	return strings.Join(words, " ")
}

// quoted is text in the double quotes of systemd.
func quoted(text string) string {
	return `"` + strings.NewReplacer(
		`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`, "%", "%%",
	).Replace(text) + `"`
}

// specifiers is text without anything that systemd would replace.
func specifiers(text string) string {
	return strings.ReplaceAll(text, "%", "%%")
}
