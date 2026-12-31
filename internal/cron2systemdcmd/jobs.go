package cron2systemdcmd

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	envSuffix = unitfile.ServiceSuffix + ".env"
	// commandVariable holds the command of a job that not every user may read.
	commandVariable = "CRON_COMMAND"
	// plainProgram is what plainCommand takes for a program.
	plainProgram = `\s*(\[|[\w./+-]+(\s+[a-z][a-z-]*)?)(\s+(/[\w./+-]+|-\w{1,3}|--[\w-]+|\d{1,2}|\]|` +
		`[012&]?>{1,2}\s*/[\w./-]+|[012]?>&[012]))*`
	// mailer is the unit of systemd-cron that mails how a service ended, with its output.
	mailer = "cron-mail@.service"
)

var (
	// plainCommand matches a command without words that may be a secret: programs, each with the name of one of its
	// commands at most, options without values, paths and small numbers, and what joins them.
	plainCommand = regexp.MustCompile(`^` + plainProgram + `(\s*(&&|\|\|?|;)\s*` + plainProgram + `)*[\s;]*$`)
	// directory matches what changes the directory in a command.
	directory = regexp.MustCompile(`\bcd\s+\S*[^\s;&]`)
	// program matches the paths in a command.
	program = regexp.MustCompile(`/[\w./+-]*\w`)
	// noProgram matches the words that may hold a secret and name no program: the variables before a command, whose
	// quotes may hold blanks, and the addresses, whose host has a dot.
	noProgram = regexp.MustCompile(`^(\s*\w+=('[^']*'|"(\\.|[^"\\])*"|\\.|[^\s'"\\])*)+\s+|\S*://\S*|` +
		`(^|\s)[^\s/]*\w\.\w[^\s/]*/\S*`)
	// script matches the suffix of a script.
	script = regexp.MustCompile(`\.(sh|bash|py|pl|php|rb)$`)
	// notName matches what glus does not use in the name of a unit.
	notName = regexp.MustCompile(`[^\w.-]+`)
)

// timer is a job with the units that glus writes for it.
type timer struct {
	*crontab.Job

	// name is that of its units, without their suffixes.
	name string
	// cron is the name of the cron whose job it is.
	cron string
	// hidden tells that its command and its variables go to a file that not every user may read.
	hidden bool
}

// name is the name of the units of the job: that of its table, when a package or the administrator gave the table one
// of its own, or else that of the first program of its command that does not only run another one.
func name(job *crontab.Job) string {
	text := path.Base(job.Table)

	if path.Dir(job.Table) != crontab.Dir {
		// The directory where the job works says little of it.
		runs := strings.TrimLeft(directory.ReplaceAllString(job.Command, ""), " ;&")
		if job.Private != "" {
			// Every user may list the units.
			runs = noProgram.ReplaceAllString(runs, "")
		}

		first, _, _ := strings.Cut(runs, " ")
		text = path.Base(first)

		for _, found := range program.FindAllString(runs, -1) {
			text = path.Base(found)
			if !runsOthers(text) {
				break
			}
		}
	}

	text = strings.Trim(notName.ReplaceAllString(script.ReplaceAllString(text, ""), "-"), "-.")
	if text == "" {
		return "job"
	}

	return text
}

// runsOthers tells whether the program says little of a job, since it runs what follows it.
func runsOthers(program string) bool {
	return slices.Contains([]string{
		"sh",
		"bash",
		"env",
		"test",
		"nice",
		"ionice",
		"flock",
		"timeout",
		"sudo",
		"chronic",
		"systemd-cat",
		"php",
		"perl",
		"python",
		"python3",
		"ruby",
		"null",
	}, program)
}

// timers name the units of the jobs of the cron. The units that something else wrote keep their names, and so do the
// others of the list. systemd-cron passes over a table of /etc/cron.d when a timer is called as it, so those of kept
// name none.
func timers(root *fsroot.Root, cron string, jobs, kept []crontab.Job) ([]timer, error) {
	const firstSuffix = 2

	// Once a name is taken, later jobs can skip all the suffixes already tried for it.
	next := make(map[string]int, len(jobs)+len(kept))
	for index := range kept {
		next[path.Base(kept[index].Table)] = firstSuffix
	}

	list := make([]timer, 0, len(jobs))

	for index := range jobs {
		job := &jobs[index]
		base := name(job)
		item := timer{Job: job, name: base, cron: cron, hidden: hides(job)}

		for {
			if next[item.name] == 0 {
				_, err := item.checkName(root)
				if err == nil {
					break
				}

				if !errors.Is(err, fs.ErrExist) {
					return nil, err
				}
			}

			number := max(firstSuffix, next[base])
			next[base] = number + 1
			item.name = base + "-" + strconv.Itoa(number)
		}

		next[item.name] = firstSuffix

		list = append(list, item)
	}

	return list, nil
}

func requireAbsent(root *fsroot.Root, file string) error {
	_, err := root.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	return fmt.Errorf("%s: %w", file, fs.ErrExist)
}

// checkName returns fs.ErrExist if another job owns the name. Otherwise it returns the path of any environment
// file that the previous service used, so that only that file can be removed.
func (t *timer) checkName(root *fsroot.Root) (string, error) {
	err := requireAbsent(root, path.Join(initsys.Scripts, t.name))
	if err != nil {
		return "", err
	}

	var service string

	for _, suffix := range []string{unitfile.ServiceSuffix, unitfile.TimerSuffix} {
		file, _ := unitfile.File(root, t.name+suffix)
		if file == "" {
			// systemd ignores a dangling link, but writing the unit would replace it.
			err = requireAbsent(root, t.file(suffix))
			if err != nil {
				return "", err
			}

			continue
		}

		text := unitfile.Text(root, file)
		if !strings.HasPrefix(text, crontab.Written+" from ") {
			return "", fmt.Errorf("%s: %w", file, fs.ErrExist)
		}

		if file == t.file(unitfile.ServiceSuffix) {
			service = text
		}
	}

	// The environment file has no heading of its own. Only the service that glus wrote can identify it.
	env := t.file(envSuffix)

	info, err := root.Lstat(env)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	if !info.Mode().IsRegular() || !strings.Contains(service, "\nEnvironmentFile="+env+"\n") {
		return "", fmt.Errorf("%s: %w", env, fs.ErrExist)
	}

	return path.Join(root.RealDir(initsys.Units), path.Base(env)), nil
}

// hides tells whether the units of the job would show what its table does not: systemd shows the units to every user.
func hides(job *crontab.Job) bool {
	if job.Private == "" {
		return false
	}

	for name := range job.Variables {
		if !shown(name) {
			return true
		}
	}

	return !plainCommand.MatchString(job.Command)
}

// shown tells whether the variable called name holds no secret: those of cron itself and of the locale.
func shown(name string) bool {
	return strings.HasPrefix(name, "LC_") || slices.Contains([]string{
		crontab.ShellVariable, crontab.HomeVariable, "PATH", crontab.MailVariable, "MAILFROM", "LANG", "TZ",
		crontab.ZoneVariable, crontab.DelayVariable, "CRON_MAIL_SUCCESS", "CONTENT_TYPE", "CONTENT_TRANSFER_ENCODING",
	}, name)
}

// unit is the name of the unit of the timer.
func (t *timer) unit() string { return t.name + unitfile.TimerSuffix }

// file is the path of a unit of the timer with the suffix.
func (t *timer) file(suffix string) string { return path.Join(initsys.Units, t.name+suffix) }

// heading are the first lines of the units of the timer.
func (t *timer) heading() []string {
	return []string{
		t.Heading(t.cron), "[Unit]", "Description=Job of cron in " + unitfile.Specifiers(t.Where()),
	}
}

// service is the text of the service that runs the job as cron does: with its shell, in the directory of its user, and
// leaving alone what it leaves in the background. mails tells whether systemd-cron can mail its output.
func (t *timer) service(mails bool) string {
	lines := t.heading()

	if mails && t.Mail != crontab.MailNever {
		lines = append(lines, "OnFailure=cron-mail@%n:Failure.service")
	}

	if mails && t.Mail == crontab.MailOutput {
		lines = append(lines, "OnSuccess=cron-mail@%n:Success:nonempty.service")
	}

	home := cmp.Or(t.Variables[crontab.HomeVariable], "~")

	// cron-mail@.service only takes for output of a job what the journal has from cron.
	lines = append(lines, "", "[Service]", "Type=oneshot", "User="+t.User, "SyslogFacility=cron",
		"WorkingDirectory=-"+unitfile.Specifiers(home), "KillMode=process", "IgnoreSIGPIPE=false")

	if t.Nice != 0 {
		lines = append(lines, "Nice="+strconv.Itoa(t.Nice))
	}

	for _, name := range slices.Sorted(maps.Keys(t.Variables)) {
		// These two are the times of the timer.
		if (shown(name) || !t.hidden) && name != crontab.ZoneVariable && name != crontab.DelayVariable {
			lines = append(lines, "Environment="+unitfile.Quoted(name+"="+t.Variables[name]))
		}
	}

	if t.Input != "" {
		lines = append(lines, "StandardInput=data",
			"StandardInputData="+base64.StdEncoding.EncodeToString([]byte(t.Input)))
	}

	shell := cmp.Or(t.Variables[crontab.ShellVariable], crontab.PlainShell)
	start := "ExecStart=" + unitfile.CommandLine([]string{shell, "-c"}) + " "

	if t.hidden {
		lines = append(lines, "EnvironmentFile="+t.file(envSuffix), start+"${"+t.commandKey()+"}")
	} else {
		lines = append(lines, start+unitfile.CommandLine([]string{t.Command}))
	}

	return strings.Join(lines, "\n") + "\n"
}

// A variable of the table must never take the place of the command in ExecStart.
func (t *timer) commandKey() string {
	key := commandVariable
	for {
		if _, set := t.Variables[key]; !set {
			return key
		}

		key += "_"
	}
}

// secrets is the text of the file that holds what systemd would show of the job.
func (t *timer) secrets() string {
	variables := map[string]string{t.commandKey(): t.Command}

	for name, value := range t.Variables {
		if !shown(name) {
			variables[name] = value
		}
	}

	return unitfile.Variables(variables)
}

// triggers are the settings of [Timer] that tell when the job runs.
func (t *timer) triggers() []string {
	schedule := t.Schedule

	switch {
	case schedule.Boot:
		// cron starts among the last services, and a timer among the first ones.
		return []string{"OnBootSec=1min"}
	case schedule.Times == nil:
		// The time since the timer started, and not since the system did, which may be past when glus starts it.
		return []string{"OnActiveSec=" + span(schedule.First), "OnUnitActiveSec=" + span(schedule.Every)}
	}

	calendars := schedule.Times.Calendars()

	lines := make([]string, 0, len(calendars))
	for _, calendar := range calendars {
		lines = append(lines, "OnCalendar="+strings.TrimSpace(calendar+" "+schedule.Zone))
	}

	if t.CatchUp {
		lines = append(lines, "Persistent=true")
	}

	return lines
}

// timer is the text of the timer that starts the service.
func (t *timer) timer() string {
	lines := append(append(t.heading(), "", "[Timer]"), t.triggers()...)

	if t.Delay > 0 {
		lines = append(lines, "RandomizedDelaySec="+span(t.Delay))
	}

	return strings.Join(append(lines, "", "[Install]", "WantedBy=timers.target"), "\n") + "\n"
}

// span writes a time as systemd reads it, as 1h30m.
func span(length time.Duration) string {
	text := length.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}

	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}

	return text
}

// words tell the timer in the plan: when it runs its job, as whom and what, but for what it hides.
func (t *timer) words() string {
	text := t.Command
	if t.hidden {
		words := append(strings.Fields(noProgram.ReplaceAllString(text, "")), "")
		if words[0] != text {
			text = words[0] + " …"
		}
	}

	return t.unit() + ", for " + t.Where() + ": " + strings.Join(t.triggers(), " ") + ", as " + t.User + ": " + text
}
