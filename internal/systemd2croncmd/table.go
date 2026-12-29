package systemd2croncmd

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	written = "# Written by glus systemd2cron"
	// longestLine is what fcron, the cron of Debian and dcron take of a line, but for a few bytes.
	longestLine = 990
)

var (
	errInterval = errors.New(
		"cannot run a job so often: only every few minutes that divide an hour, hours that divide " +
			"a day, a day or a week",
	)
	errMinute = errors.New("cannot run a job more than once in a minute")
	errZone   = errors.New("has no time zone for its jobs")
	errEither = errors.New("cannot run a job on some days of the month and also on some days of the week")
	errEnd    = errors.New("ends a command at the % after a backslash: put it in a script")
	errLong   = errors.New("takes no line so long: put the command in a script")
	errLines  = errors.New("takes no variable of several lines")
	errBlanks = errors.New("takes several blanks for one: put the command in a script")
	errWord   = errors.New("puts a time in place of @daily and the like, in a command too: put it in a script")

	// plainValue matches the values that a table takes in quotes.
	plainValue = regexp.MustCompile(`^[^"'\\\n]*$`)
	// systemdCronValue matches those that systemd-cron gives to systemd as they are.
	systemdCronValue = regexp.MustCompile(`^(?:[^\s"'\\%]+(?: +[^\s"'\\%]+)*)?$`)
	// severalBlanks matches what systemd-cron makes a single blank of.
	severalBlanks = regexp.MustCompile(`\t| {2}`)
	// fcronWord matches what check_system_crontabs replaces in all of the tables.
	fcronWord = regexp.MustCompile(`@(?:yearly|annually|monthly|weekly|daily|midnight|hourly)`)
	// oddBackslashes matches a "%" with a backslash of its own: with one more, cronie ends the command there.
	oddBackslashes = regexp.MustCompile(`(?:^|[^\\])(?:\\\\)*\\%`)
	// tableName matches what is not in the names of /etc/cron.d that every cron reads.
	tableName = regexp.MustCompile(`[^\w-]+`)
)

// table writes the tables of a cron.
type table struct {
	// cron is its name.
	cron string
	// variables tells that a table sets variables for its own jobs alone.
	variables bool
	// percent tells that a "%" of a command needs a backslash.
	percent bool
}

func tableOf(cron string) *table {
	own := slices.Contains([]string{crontab.Cronie, crontab.Vixie, crontab.SystemdCron}, cron)

	return &table{cron: cron, variables: own, percent: own}
}

// name is the name of the file for a timer.
func (t *table) name(timer string) string {
	name := tableName.ReplaceAllString(strings.TrimSuffix(timer, unitfile.TimerSuffix), "-")
	if t.cron == crontab.SystemdCron {
		// It takes a table with the name of a timer for the job of that timer.
		name += "-cron"
	}

	return name
}

// heading is the first line of the table of a timer.
func heading(timer string) string { return written + " from " + timer }

// text is the table of the job, and what the cron does in another way.
func (t *table) text(job *task) (string, error) {
	var lines []string

	variables := maps.Clone(job.variables)

	if t.variables {
		lines = t.assignments(job, variables)
	}

	for _, schedule := range job.schedules {
		line, err := t.line(job, schedule, variables)
		if err != nil {
			return "", fmt.Errorf("%s %w", t.cron, err)
		}

		lines = append(lines, line)
	}

	for _, line := range lines {
		err := t.takes(line)
		if err != nil {
			return "", fmt.Errorf("%s %w", t.cron, err)
		}
	}

	return heading(job.timer) + "\n" + strings.Join(lines, "\n") + "\n", nil
}

// assignments are the lines that set variables, which it takes from variables, and the options that are variables.
func (t *table) assignments(job *task, variables map[string]string) []string {
	var lines []string

	// cronie does not run a job that cannot start in its HOME.
	away := t.cron == crontab.Cronie && job.homeless
	if away {
		variables[crontab.HomeVariable] = cmp.Or(variables[crontab.HomeVariable], job.home)

		lines = append(lines, setting(crontab.HomeVariable, "/"))
	}

	for _, name := range slices.Sorted(maps.Keys(variables)) {
		if away && name == crontab.HomeVariable {
			continue
		}

		if value := variables[name]; t.plain(value) {
			// The shell of the table runs the script of the job alone.
			if name != crontab.ShellVariable || t.ownShell(job) {
				lines = append(lines, setting(name, value))
			}

			delete(variables, name)
		}
	}

	return append(lines, t.options(job)...)
}

// setting is the line of a table that sets a variable.
func setting(name, value string) string { return name + `="` + value + `"` }

// options are the lines that set the variables with which the table tells when and how the job runs.
func (t *table) options(job *task) []string {
	var lines []string

	if zone := job.schedules[0].Zone; zone != "" && t.cron != crontab.Vixie {
		lines = append(lines, setting(crontab.ZoneVariable, zone))
	}

	if t.waits(job) {
		lines = append(lines, setting(crontab.DelayVariable, strconv.Itoa(int(job.delay/time.Minute))))
	}

	if t.cron == crontab.SystemdCron && job.catchUp {
		lines = append(lines, setting("PERSISTENT", yes))
	}

	if t.cron == crontab.SystemdCron && job.mail == crontab.MailFailure {
		lines = append(lines, setting("CRON_MAIL_SUCCESS", "never"))
	}

	return lines
}

// takes tells why the cron would not take the line of a table as it is.
func (t *table) takes(line string) error {
	switch {
	case t.cron == crontab.Fcron && fcronWord.MatchString(line):
		return errWord
	case strings.Contains(line, "\n"):
		return errLines
	case len(line) > longestLine && slices.Contains([]string{crontab.Fcron, crontab.Vixie, crontab.Dcron}, t.cron):
		return errLong
	default:
		return nil
	}
}

// plain tells whether the job gets the value as it is from a table.
func (t *table) plain(value string) bool {
	return plainValue.MatchString(value) && (t.cron != crontab.SystemdCron || systemdCronValue.MatchString(value))
}

// ownShell tells whether the shell of the variables of the job runs its script, as cron does.
func (t *table) ownShell(job *task) bool {
	return t.variables && job.shell != "" && job.shell == job.variables[crontab.ShellVariable]
}

// waits tells whether the cron itself waits for the random delay of the job, before its command.
func (t *table) waits(job *task) bool {
	if job.delay == 0 || job.schedules[0].Times == nil {
		return false
	}

	switch t.cron {
	case crontab.Fcron:
		return job.delay <= crontab.LongestJitter && job.delay%time.Second == 0
	case crontab.Cronie, crontab.SystemdCron:
		return job.delay <= crontab.LongestDelay && job.delay%time.Minute == 0 &&
			!slices.ContainsFunc(job.schedules, t.tests)
	default:
		return false
	}
}

// tests tells whether the command has to look at the day of the week, since the cron takes any of the two days.
func (t *table) tests(schedule crontab.Schedule) bool {
	return schedule.Times != nil && schedule.Times.Limited() &&
		slices.Contains([]string{crontab.Cronie, crontab.Vixie, crontab.Dcron}, t.cron)
}

// line is the line of the job for one of its schedules.
func (t *table) line(job *task, schedule crontab.Schedule, variables map[string]string) (string, error) {
	when, err := t.when(job, schedule)
	if err != nil {
		return "", err
	}

	text := t.command(job, schedule, variables)

	switch {
	case t.cron == crontab.Cronie && oddBackslashes.MatchString(text):
		return "", errEnd
	case t.cron == crontab.SystemdCron && severalBlanks.MatchString(text):
		return "", errBlanks
	case t.cron == crontab.Vixie:
		// It makes one of two backslashes.
		text = strings.NewReplacer(`\\`, `\\\\`, `\%`, `\\%`).Replace(text)
	}

	if t.percent {
		text = strings.ReplaceAll(text, "%", `\%`)
	}

	switch {
	case t.cron == crontab.Dcron && job.user != crontab.Administrator:
		return when + " su -s " + crontab.PlainShell + " -c " + cli.ShellWord(text) + " " + job.user, nil
	case t.cron == crontab.Dcron:
		return when + " " + text, nil
	case t.cron == crontab.Cronie && job.mail == crontab.MailFailure:
		return when + " " + job.user + " -n " + text, nil
	default:
		return when + " " + job.user + " " + text, nil
	}
}

// when are the words of the line that tell when the job runs, with its options for fcron.
func (t *table) when(job *task, schedule crontab.Schedule) (string, error) {
	switch {
	case schedule.Zone != "" && (t.cron == crontab.Vixie || t.cron == crontab.Dcron):
		return "", errZone
	case schedule.Boot && t.cron != crontab.Fcron:
		return "@reboot", nil
	case schedule.Times == nil && schedule.Every%time.Minute != 0:
		return "", errMinute
	case t.cron == crontab.Fcron:
		return t.fcron(job, schedule), nil
	}

	times := schedule.Times
	if times == nil {
		times = crontab.Every(schedule.Every)
	}

	switch {
	case times == nil:
		return "", errInterval
	case times.Either && (t.cron == crontab.Dcron || t.cron == crontab.SystemdCron):
		return "", errEither
	}

	fields := times.Fields()
	if t.tests(schedule) {
		// The command looks at the day of the week.
		others, _, _ := strings.CutLast(fields, " ")
		fields = others + " *"
	}

	return fields, nil
}

// words tell when the job runs, as whom and what.
func (t *table) words(job *task) string {
	times := make([]string, 0, len(job.schedules))

	for _, schedule := range job.schedules {
		// The table is written already, so every schedule has its times.
		when, err := t.when(job, schedule)
		if err == nil {
			times = append(times, when)
		}
	}

	return strings.Join(times, " | ") + ", as " + job.user + ": " + job.command
}

// catchesUp tells whether the cron runs a job later when the system was off at its time.
func (t *table) catchesUp() bool { return t.cron == crontab.Fcron || t.cron == crontab.SystemdCron }

// mailsFailures tells whether the cron can mail the output of the jobs that fail alone.
func (t *table) mailsFailures() bool { return t.cron != crontab.Vixie && t.cron != crontab.Dcron }

// fcron are the options and the times of a line of fcron. The options begin with reset, since those of the other
// tables of the system reach this one.
func (t *table) fcron(job *task, schedule crontab.Schedule) string {
	options := []string{"reset"}

	switch job.mail {
	case crontab.MailFailure:
		options = append(options, "erroronlymail")
	case crontab.MailNever:
		options = append(options, "mail(false)")
	case crontab.MailOutput:
	}

	if address := job.variables[crontab.MailVariable]; address != "" {
		options = append(options, "mailto("+address+")")
	}

	if job.nice != 0 {
		options = append(options, "nice("+strconv.Itoa(job.nice)+")")
	}

	switch {
	case schedule.Boot:
		// @reboot takes the options of the other tables, and also runs the job when fcron reads the table. The time is
		// one that does not come before another start.
		return "@" + strings.Join(append(options, "runatreboot", "runonce"), ",") + " 3650d"
	case schedule.Times == nil:
		first := strconv.Itoa(int(schedule.First/time.Second)) + "s"

		return "@" + strings.Join(append(options, "rebootreset", "first("+first+")"), ",") + " " +
			strconv.Itoa(int(schedule.Every/time.Minute))
	}

	if schedule.Zone != "" {
		options = append(options, "timezone("+schedule.Zone+")")
	}

	if job.catchUp {
		options = append(options, "bootrun")
	}

	if t.waits(job) {
		options = append(options, "jitter("+strconv.Itoa(int(job.delay/time.Second))+")")
	}

	if schedule.Times.Either {
		options = append(options, "dayor")
	}

	return "&" + strings.Join(options, ",") + " " + schedule.Times.Fields()
}

// command is the command of the job, after what systemd does for it and the cron does not.
func (t *table) command(job *task, schedule crontab.Schedule, variables map[string]string) string {
	var steps []string

	if t.tests(schedule) {
		steps = append(steps, dayTest(schedule))
	}

	if wait := job.second + schedule.First; wait > 0 && (schedule.Times != nil || schedule.Boot) {
		steps = append(steps, "sleep "+strconv.Itoa(int(wait/time.Second)))
	}

	if job.delay > 0 && !t.waits(job) {
		steps = append(steps, `sleep "$(shuf -n 1 -i 0-`+strconv.Itoa(int(job.delay/time.Second))+`)"`)
	}

	if job.nice != 0 && t.cron != crontab.Fcron {
		steps = append(steps, "renice -n "+strconv.Itoa(job.nice)+" -p $$ > /dev/null")
	}

	if t.cron == crontab.Fcron && schedule.Zone != "" && job.variables["TZ"] == "" {
		// fcron gives the zone of the times to the job.
		steps = append(steps, "unset TZ")
	}

	steps = append(steps, t.exports(job, variables)...)
	steps = append(steps, job.before...)
	steps = append(steps, t.enter(job)...)

	text := job.command
	if t.ownShell(job) {
		text = job.script
	}

	return strings.Join(append(steps, text), "; ")
}

// enter takes the job to its directory, unless the cron starts it there: fcron starts it in the home that any table of
// the system sets, and dcron in that of root.
func (t *table) enter(job *task) []string {
	home := cmp.Or(job.variables[crontab.HomeVariable], job.home)
	if t.variables && !job.homeless && job.dir == home {
		return nil
	}

	return []string{"cd " + cli.ShellWord(job.dir) + job.unlessThere}
}

// dayTest ends the command on the other days of the week.
func dayTest(schedule crontab.Schedule) string {
	date := "date +%w"
	if schedule.Zone != "" {
		date = "TZ=" + schedule.Zone + " " + date
	}

	_, weekdays, _ := strings.CutLast(schedule.Times.Fields(), " ")

	return date + " | grep -q '[" + weekdays + "]' || exit 0"
}

// exports sets the variables that the table does not.
func (t *table) exports(job *task, variables map[string]string) []string {
	variables = maps.Clone(variables)
	delete(variables, crontab.MailVariable)
	delete(variables, crontab.ShellVariable)

	if t.cron == crontab.Fcron && variables[crontab.HomeVariable] == "" {
		variables[crontab.HomeVariable] = job.home
	}

	if len(variables) == 0 {
		return nil
	}

	words := []string{"export"}
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		words = append(words, name+"="+cli.ShellWord(variables[name]))
	}

	return []string{strings.Join(words, " ")}
}
