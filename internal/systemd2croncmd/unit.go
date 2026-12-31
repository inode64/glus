package systemd2croncmd

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	pathVariable = "PATH"
	// servicePath is the PATH that systemd gives to the services, and that of the crons is shorter.
	servicePath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	yes         = "yes"
)

var (
	errSpan      = errors.New("is no time that glus can follow")
	errSpecifier = errors.New("has a % that glus does not know")
	errVariables = errors.New("holds what a shell reads in another way than systemd")
	errPattern   = errors.New("may be several files")

	// timeSpan matches a number of a time, with its unit.
	timeSpan = regexp.MustCompile(`^\s*(\d+)\s*([a-zA-Z]*)`)
	// variable matches a variable that systemd replaces in a word.
	variable = regexp.MustCompile(`\$\$|\$\{(\w+)\}`)
	// quotable matches a variable, and what the double quotes of a shell need a backslash for.
	quotable = regexp.MustCompile(`\$\$|\$\{\w+\}|["\\$` + "`" + `]`)
	// wholeVariable matches a word that is a variable, which systemd replaces with several words.
	wholeVariable = regexp.MustCompile(`^\$[A-Za-z_]\w*$`)
	// variableName matches the names that systemd takes.
	variableName = regexp.MustCompile(`^[A-Za-z_]\w*$`)
	// assignmentLine matches the lines of a file of variables that a shell and systemd read alike.
	assignmentLine = regexp.MustCompile(
		`^[ \t]*(#.*|[A-Za-z_]\w*=([\w@%+=:,./-]*|'[^']*'|"([^"\\$` + "`" + `]|\\["\\$` + "`" + `])*")[ \t]*)?$`,
	)
)

// task is a timer as cron can run it.
type task struct {
	variables map[string]string
	// timer is the name of its unit, and file that of its table.
	timer, file string
	user, home  string
	// shell and script are the command that the service gives to a shell, or empty when it runs none.
	shell, script string
	// command is the command line for a shell, and before what goes in front of it.
	command string
	// dir is the directory where the command runs, and unlessThere what the shell does without it.
	dir, unlessThere string
	before           []string
	schedules        []crontab.Schedule
	// lost are the settings without an equivalent, and problems what keeps glus from converting the timer.
	lost, problems []string
	// fileErrors matter only when a new cron line must read the service's environment files.
	fileErrors []string
	// delay is the longest random wait.
	delay   time.Duration
	nice    int
	mail    crontab.Mail
	catchUp bool
	// homeless tells that the directory of HOME is not there.
	homeless bool
}

// reading makes a task out of the units of a timer.
type reading struct {
	*task

	root           *fsroot.Root
	timer, service unitfile.Settings
	// name is that of the service, for its specifiers.
	name string
	// uid and gid are the numbers of the user of the job and of its group.
	uid, gid string
	// unwrapped tells that the shell of cron can run the script of the job, instead of another shell.
	unwrapped bool
}

// read makes a task of the timer.
func read(root *fsroot.Root, timer unitfile.Unit) *task {
	work := &reading{
		root: root, timer: unitfile.ReadSettings(root, timer), service: nil, name: "",
		uid: "", gid: "", unwrapped: false,
		task: &task{
			timer:       timer.Name,
			file:        "",
			user:        crontab.Administrator,
			home:        "/root",
			shell:       "",
			script:      "",
			command:     "",
			before:      nil,
			dir:         "/",
			unlessThere: "",
			variables:   map[string]string{},
			schedules:   nil,
			delay:       0,
			nice:        0,
			mail:        crontab.MailFailure,
			catchUp:     false,
			homeless:    false,
			lost:        nil,
			problems:    nil,
			fileErrors:  nil,
		},
	}

	work.name = strings.TrimSuffix(timer.Name, unitfile.TimerSuffix) + unitfile.ServiceSuffix
	if other := work.timer.Last("Timer.Unit"); other != "" {
		work.name = other
	}

	unit, found := unitfile.Find(root, work.name)
	if !found || path.Ext(work.name) != unitfile.ServiceSuffix {
		work.refuse("starts " + work.name + ", which is no service of the system")

		return work.task
	}

	work.service = unitfile.ReadSettings(root, unit)

	work.classify()
	work.times()
	work.account()
	// systemd looks at the conditions before it reads any file.
	work.conditions()
	work.environment()
	work.environmentFiles()
	work.priorities()
	work.output()
	work.commands()

	slices.Sort(work.lost)
	work.lost = slices.Compact(work.lost)

	return work.task
}

func (r *reading) refuse(text string) { r.problems = append(r.problems, text) }

// fail refuses the timer when err is not nil, for the value of a setting.
func (r *reading) fail(key, value string, err error) {
	if err != nil {
		r.refuse(key + "=" + value + " " + err.Error())
	}
}

// ignored tells whether the setting changes nothing in what the job does, or has it read apart.
func ignored(key string) bool {
	section, name, _ := strings.Cut(key, ".")

	switch section {
	case "Install":
		return true
	case "Unit":
		return slices.Contains([]string{
			"Description", "Documentation", "After", "Before", "DefaultDependencies", "Conflicts", "StopWhenUnneeded",
			"IgnoreOnIsolate", "OnFailure", "OnSuccess", "SourcePath", "CollectMode",
		}, name)
	case "Timer":
		return slices.Contains([]string{
			"OnCalendar", "OnBootSec", "OnStartupSec", "OnActiveSec", "OnUnitActiveSec", "OnUnitInactiveSec", "Unit",
			"Persistent", "RandomizedDelaySec", "FixedRandomDelay", "AccuracySec", "RemainAfterElapse",
		}, name)
	default:
		return slices.Contains([]string{
			"Type",
			"User",
			"Group",
			"WorkingDirectory",
			"Environment",
			"EnvironmentFile",
			"ExecStartPre",
			"ExecStart",
			"ExecStartPost",
			"ExecReload",
			"Nice",
			"IOSchedulingClass",
			"IOSchedulingPriority",
			"UMask",
			"StandardInput",
			"StandardOutput",
			"StandardError",
			"KillMode",
			"KillSignal",
			"SendSIGHUP",
			"SendSIGKILL",
			"IgnoreSIGPIPE",
			"SyslogIdentifier",
			"SyslogLevel",
			"SyslogFacility",
			"SyslogLevelPrefix",
			"LogLevelMax",
			"TimeoutStopSec",
			"NotifyAccess",
			"GuessMainPID",
		}, name)
	}
}

// refused tells whether the job would do something else without the setting.
func refused(key string) bool {
	return slices.Contains([]string{
		"Timer.OnClockChange", "Timer.OnTimezoneChange", "Service.DynamicUser", "Service.RootDirectory",
		"Service.RootImage", "Service.LoadCredential", "Service.LoadCredentialEncrypted", "Service.SetCredential",
		"Service.SetCredentialEncrypted", "Service.ExecCondition", "Service.ExecStop", "Service.ExecStopPost",
		"Service.RuntimeDirectory", "Service.StateDirectory", "Service.CacheDirectory", "Service.LogsDirectory",
		"Service.StandardInputData", "Service.StandardInputText", "Service.RemainAfterExit", "Service.BindPaths",
		"Service.BindReadOnlyPaths",
	}, key)
}

// classify looks at the settings that glus does not convert.
func (r *reading) classify() {
	for _, settings := range []unitfile.Settings{r.timer, r.service} {
		for key := range settings {
			_, name, _ := strings.Cut(key, ".")
			value := settings.Last(key)
			off := slices.Contains([]string{"no", "false", "off", "0"}, value)
			mails := strings.HasPrefix(value, "cron-mail@")

			switch {
			case off:
			case refused(key):
				r.refuse(name + "= changes what the job does")
			case strings.HasPrefix(name, "Condition"), strings.HasPrefix(name, "Assert"):
			case !ignored(key), strings.HasPrefix(key, "Unit.On") && !mails:
				r.lost = append(r.lost, name)
			}
		}
	}

	r.mailing()
}

// mailing tells when the job mails its output: always, when systemd-cron mails it after a success, and only after a
// failure otherwise, since systemd tells which units failed.
func (r *reading) mailing() {
	if strings.Contains(strings.Join(r.service["Unit.OnSuccess"], " "), "cron-mail@") {
		r.mail = crontab.MailOutput
	}
}

// times reads when the timer starts the service.
func (r *reading) times() {
	r.catchUp = isTrue(r.timer.Last("Timer.Persistent"))
	r.delay = r.span("Timer.RandomizedDelaySec")

	if calendars := r.timer["Timer.OnCalendar"]; len(calendars) > 0 {
		schedules, second, err := crontab.Calendars(calendars)
		r.fail("OnCalendar", strings.Join(calendars, ", "), err)
		// The second of the minute belongs to the calendars, not to an additional boot trigger.
		for index := range schedules {
			schedules[index].First = second
		}

		r.schedules = schedules

		if len(schedules) > 0 && !crontab.HasZone(r.root, schedules[0].Zone) {
			r.refuse("OnCalendar= has the time zone " + schedules[0].Zone + ", which the system does not have")
		}
	}

	first := r.soonest("OnActiveSec", "OnBootSec", "OnStartupSec")
	every := r.soonest("OnUnitActiveSec", "OnUnitInactiveSec")

	switch {
	case every > 0:
		if first < 0 {
			first = every
		}

		r.schedules = append(
			r.schedules,
			crontab.Schedule{Times: nil, Zone: "", Every: every, First: first, Boot: false},
		)
	case first >= 0:
		// cron starts among the last services, about a minute after the kernel.
		if first <= time.Minute {
			first = 0
		}

		r.schedules = append(r.schedules, crontab.Schedule{Times: nil, Zone: "", Every: 0, First: first, Boot: true})
	}

	if len(r.schedules) == 0 && len(r.problems) == 0 {
		r.refuse("has no time to run")
	}
}

// soonest is the shortest time that any of the settings called names has, since each one of them starts the service,
// or below zero.
func (r *reading) soonest(names ...string) time.Duration {
	soonest := time.Duration(-1)

	for _, name := range names {
		for _, value := range r.timer["Timer."+name] {
			total, err := span(value)
			r.fail(name, value, err)

			if soonest < 0 || total < soonest {
				soonest = total
			}
		}
	}

	return soonest
}

// isTrue reads a boolean of systemd.
func isTrue(value string) bool {
	return slices.Contains([]string{"1", yes, "y", "true", "t", "on"}, strings.ToLower(value))
}

// span reads a setting with a time.
func (r *reading) span(key string) time.Duration {
	value := r.timer.Last(key)
	total, err := span(value)
	_, name, _ := strings.Cut(key, ".")
	r.fail(name, value, err)

	return total
}

// span reads a time as systemd does, as 1h 30min or 90, which are seconds.
func span(text string) (time.Duration, error) {
	const (
		day  = 24 * time.Hour
		week = 7 * day
		// longest is far above any timer, and below what a Duration holds.
		longest = 10 * 365 * day
	)

	var total time.Duration

	for rest := strings.TrimSpace(text); rest != ""; {
		match := timeSpan.FindStringSubmatch(rest)
		if match == nil {
			return 0, errSpan
		}

		var unit time.Duration

		switch match[2] {
		case "", "s", "sec", "second", "seconds":
			unit = time.Second
		case "m", "min", "minute", "minutes":
			unit = time.Minute
		case "h", "hr", "hour", "hours":
			unit = time.Hour
		case "d", "day", "days":
			unit = day
		case "w", "week", "weeks":
			unit = week
		default:
			return 0, errSpan
		}

		number, err := strconv.Atoi(match[1])
		if err != nil || number > int(longest/unit) || total > longest {
			return 0, errSpan
		}

		total += time.Duration(number) * unit
		rest = strings.TrimSpace(rest[len(match[0]):])
	}

	return total, nil
}

// account reads the user of the service, with its home, and the directory where it runs.
func (r *reading) account() {
	r.user = r.specifiers("User", r.service.Last("Service.User"))
	if r.user == "" {
		r.user = crontab.Administrator
	}

	const (
		idField    = 2
		groupField = 3
		homeField  = 5
	)

	user := accountOf(r.root, "/etc/passwd", r.user)
	if len(user) > homeField {
		r.home = user[homeField]
	} else {
		r.home, user = "", make([]string, homeField)
		r.refuse("runs as " + r.user + ", which is no name of a user of the system")
	}

	r.uid, r.gid = user[idField], user[groupField]

	if group := r.service.Last("Service.Group"); group != "" {
		number := group
		if fields := accountOf(r.root, "/etc/group", group); len(fields) > idField {
			number = fields[idField]
		}

		if number != r.gid {
			r.refuse("Group=" + group + " is not the group that cron gives to " + r.user)
		}
	}

	dir, optional := strings.CutPrefix(r.service.Last("Service.WorkingDirectory"), "-")
	r.dir = r.specifiers("WorkingDirectory", dir)

	r.unlessThere = " || exit"
	if optional {
		r.unlessThere = " 2> /dev/null || cd /"
	}

	switch r.dir {
	case "":
		r.dir = "/"
	case "~":
		r.dir = r.home
	}
}

// accountOf holds the fields of name in the file, which is /etc/passwd or /etc/group, or none.
func accountOf(root *fsroot.Root, file, name string) []string {
	content, err := root.ReadFile(file)
	if err != nil {
		return nil
	}

	for line := range strings.Lines(string(content)) {
		fields := strings.Split(line, ":")
		if fields[0] == name {
			return fields
		}
	}

	return nil
}

// environment reads the variables of the service.
func (r *reading) environment() {
	r.variables[pathVariable] = servicePath

	for _, value := range r.service["Service.Environment"] {
		commands, err := unitfile.Commands(value)
		r.fail("Environment", value, err)

		for _, word := range slices.Concat(commands...) {
			// systemd ignores any other one, and a shell ends at it.
			name, text, sets := strings.Cut(r.specifiers("Environment", word), "=")
			if sets && variableName.MatchString(name) {
				r.variables[name] = text
			}
		}
	}

	info, err := r.root.Stat(cmp.Or(r.variables[crontab.HomeVariable], r.home, "/"))
	if err != nil || !info.IsDir() {
		r.homeless = true
	}

	if value, set := r.variables[crontab.MailVariable]; set && value == "" {
		r.mail = crontab.MailNever
	}
}

// Environment files can change between runs, so a new job must read them when it starts.
func (r *reading) environmentFiles() {
	for _, value := range r.service["Service.EnvironmentFile"] {
		file, optional := strings.CutPrefix(r.specifiers("EnvironmentFile", value), "-")

		readErr := r.shellReads(file, optional)
		if readErr != nil {
			r.fileErrors = append(r.fileErrors, "EnvironmentFile="+value+" "+readErr.Error())
		}

		quoted := cli.ShellWord(file)
		if optional {
			r.before = append(r.before, "[ ! -e "+quoted+" ] || { set -a; . "+quoted+"; set +a; }")
		} else {
			r.before = append(r.before, "set -a; . "+quoted+"; set +a")
		}
	}
}

// shellReads tells whether a shell of the user of the job reads the file of variables as systemd does.
func (r *reading) shellReads(file string, optional bool) error {
	if strings.ContainsAny(file, "*?[") {
		return errPattern
	}

	if !r.reaches(file) {
		return fmt.Errorf("may be out of the reach of %s: %w", r.user, errVariables)
	}

	info, err := r.root.Stat(file)
	if err != nil {
		if optional {
			return nil
		}

		return err
	}

	const read = 0o004
	if !r.allows(info, read) {
		return fmt.Errorf("may be out of the reach of %s: %w", r.user, errVariables)
	}

	content, err := r.root.ReadFileLimit(file, unitfile.Limit)
	if err != nil {
		return err
	}

	for line := range strings.Lines(string(content)) {
		if !assignmentLine.MatchString(strings.TrimSuffix(line, "\n")) {
			return errVariables
		}
	}

	return nil
}

// reaches tells whether the user of the job may enter the directories above the file.
func (r *reading) reaches(file string) bool {
	const enter = 0o001

	for dir := file; dir != "/" && dir != "."; {
		dir = path.Dir(dir)

		info, err := r.root.Stat(dir)
		if err == nil && !r.allows(info, enter) {
			return false
		}
	}

	return true
}

// allows tells whether the mode of a file gives the user of the job what the bit, one of the others, stands for. The
// groups that only /etc/group tells of the user do not count.
func (r *reading) allows(info fs.FileInfo, bit fs.FileMode) bool {
	const ownerShift, groupShift = 6, 3

	stat, isStat := info.Sys().(*syscall.Stat_t)

	switch {
	case r.user == crontab.Administrator:
		return true
	case isStat && strconv.FormatUint(uint64(stat.Uid), 10) == r.uid:
		bit <<= ownerShift
	case isStat && strconv.FormatUint(uint64(stat.Gid), 10) == r.gid:
		bit <<= groupShift
	}

	return info.Mode().Perm()&bit != 0
}

// priorities reads those of the service, and the permissions of the files that it makes.
func (r *reading) priorities() {
	const highest = 20

	if value := r.service.Last("Service.Nice"); value != "" {
		nice, err := strconv.Atoi(value)
		r.nice = nice

		if err != nil || nice < -highest || nice > highest || nice < 0 && r.user != crontab.Administrator {
			r.refuse("Nice=" + value + " is no priority that " + r.user + " may set")
		}
	}

	level := r.service.Last("Service.IOSchedulingPriority")

	switch class := r.service.Last("Service.IOSchedulingClass"); class {
	case "", "none", "0":
	case "idle", "3":
		r.before = append(r.before, "ionice -c 3 -p $$")
	case "best-effort", "2":
		if level == "" {
			level = "4"
		}

		r.before = append(r.before, "ionice -c 2 -n "+cli.ShellWord(level)+" -p $$")
	default:
		r.lost = append(r.lost, "IOSchedulingClass")
	}

	if umask := r.service.Last("Service.UMask"); umask != "" {
		r.before = append(r.before, "umask "+cli.ShellWord(umask))
	}
}

// output sends what the job writes where the service sends it.
func (r *reading) output() {
	input := r.service.Last("Service.StandardInput")
	if input != "" && input != "null" {
		r.refuse("StandardInput=" + input + " gives an input to the job")
	}

	output, known := r.redirection("StandardOutput", ">")
	failures, alsoKnown := r.redirection("StandardError", "2>")

	sent := r.service.Last("Service.StandardError")
	if output != "" && slices.Contains([]string{"", "inherit", r.service.Last("Service.StandardOutput")}, sent) {
		failures = "2>&1"
	}

	if !known || !alsoKnown {
		return
	}

	if strings.Contains(strings.ReplaceAll(output+failures, " /dev/null", ""), "/") && r.user != crontab.Administrator {
		r.refuse("StandardOutput= or StandardError= is a file that " + r.user + " may not write")
	}

	if words := strings.TrimSpace(output + " " + failures); words != "" {
		r.before = append(r.before, "exec "+words)
	}
}

// redirection is that of a shell, with its operator, for the setting called name, and whether glus knows its value.
func (r *reading) redirection(name, operator string) (string, bool) {
	value := r.specifiers(name, r.service.Last("Service."+name))
	kind, file, _ := strings.Cut(value, ":")

	switch kind {
	case "", "inherit", "journal", "syslog", "kmsg", "journal+console", "syslog+console", "kmsg+console":
		return "", true
	case "null":
		return operator + " /dev/null", true
	case "append":
		return operator + "> " + cli.ShellWord(file), true
	case "file":
		// systemd writes over the beginning of the file, and leaves the rest of it.
		return cmp.Or(strings.TrimSuffix(operator, ">"), "1") + "<> " + cli.ShellWord(file), true
	case "truncate":
		return operator + " " + cli.ShellWord(file), true
	default:
		r.refuse(name + "=" + value + " is no file")

		return "", false
	}
}

// conditions turn those of the units on a path into tests, and refuse those that glus does not know.
func (r *reading) conditions() {
	for _, settings := range []unitfile.Settings{r.timer, r.service} {
		for _, value := range settings["Unit.ConditionPathExists"] {
			r.pathExists(value)
		}

		for key := range settings {
			_, name, _ := strings.Cut(key, ".")

			switch {
			case key == "Unit.ConditionPathExists":
			case key == "Unit.ConditionACPower", key == "Unit.ConditionVirtualization":
				r.lost = append(r.lost, name)
			case strings.HasPrefix(name, "Condition"), strings.HasPrefix(name, "Assert"):
				r.refuse(name + "= decides whether the job runs")
			}
		}
	}
}

// pathExists turns the condition of value on a path into a test.
func (r *reading) pathExists(value string) {
	if strings.HasPrefix(value, "|") {
		r.refuse("ConditionPathExists=" + value + " is one of several conditions, of which one is enough")
	}

	file, absent := strings.CutPrefix(r.specifiers("ConditionPathExists", value), "!")
	if !r.reaches(file) {
		r.refuse("ConditionPathExists=" + value + " is out of the reach of " + r.user)
	}

	test := "[ -e "
	if absent {
		test = "[ ! -e "
	}

	r.before = append(r.before, test+cli.ShellWord(file)+" ] || exit 0")
}
