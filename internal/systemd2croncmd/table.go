package systemd2croncmd

import (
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
	errLong   = errors.New("takes no command so long: put it in a script")

	// plainValue matches the values that a table takes in quotes.
	plainValue = regexp.MustCompile(`^[^"'\\\n]*$`)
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
	lines := []string{heading(job.timer)}
	variables := maps.Clone(job.variables)

	if t.variables {
		lines = append(lines, t.assignments(job, variables)...)
	}

	for _, schedule := range job.schedules {
		line, err := t.line(job, schedule, variables)
		if err != nil {
			return "", fmt.Errorf("%s %w", t.cron, err)
		}

		if len(line) > longestLine && slices.Contains([]string{crontab.Fcron, crontab.Vixie, crontab.Dcron}, t.cron) {
			return "", fmt.Errorf("%s %w", t.cron, errLong)
		}

		lines = append(lines, line)
	}

	return strings.Join(lines, "\n") + "\n", nil
}

// assignments are the lines that set variables, which it takes from variables, and the options that are variables.
func (t *table) assignments(job *task, variables map[string]string) []string {
	var lines []string

	set := func(name, value string) { lines = append(lines, name+`="`+value+`"`) }

	for _, name := range slices.Sorted(maps.Keys(variables)) {
		if value := variables[name]; plainValue.MatchString(value) {
			// The shell of the table runs the script of the job alone.
			if name != crontab.ShellVariable || t.ownShell(job) {
				set(name, value)
			}

			delete(variables, name)
		}
	}

	if zone := job.schedules[0].Zone; zone != "" && t.cron != crontab.Vixie {
		set(crontab.ZoneVariable, zone)
	}

	if t.waits(job) {
		set(crontab.DelayVariable, strconv.Itoa(int(job.delay/time.Minute)))
	}

	if t.cron == crontab.SystemdCron {
		if job.catchUp {
			set("PERSISTENT", yes)
		}

		if job.mail == crontab.MailFailure {
			set("CRON_MAIL_SUCCESS", "never")
		}
	}

	return lines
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
		fields = fields[:strings.LastIndex(fields, " ")] + " *"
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

	steps = append(steps, t.exports(job, variables)...)
	steps = append(steps, job.before...)

	// fcron starts in the home that any table of the system sets.
	if start := job.variables[crontab.HomeVariable]; t.cron == crontab.Fcron ||
		job.dir != start && (start != "" || job.dir != job.home) {
		steps = append(steps, "cd "+cli.ShellWord(job.dir)+job.unlessThere)
	}

	text := job.command
	if t.ownShell(job) {
		text = job.script
	}

	return strings.Join(append(steps, text), "; ")
}

// dayTest ends the command on the other days of the week.
func dayTest(schedule crontab.Schedule) string {
	date := "date +%w"
	if schedule.Zone != "" {
		date = "TZ=" + schedule.Zone + " " + date
	}

	fields := schedule.Times.Fields()

	return date + " | grep -q '[" + fields[strings.LastIndex(fields, " ")+1:] + "]' || exit 0"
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
