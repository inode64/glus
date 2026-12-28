package crontab

import (
	"cmp"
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
	"github.com/inode64/glus/internal/unitfile"
)

const (
	fcronConf = "/etc/fcron/fcron.conf"
	// systab is the table that fcron builds from those of the system.
	systab     = "systab"
	fcronTable = "/etc/fcron/fcrontab"
	fcronSpool = "/var/spool/fcron"
	// original ends the name of the text of a table of fcron, which keeps it next to the one that it reads.
	original = ".orig"
	// builder is the program that makes the table of the system for fcron. Nothing else needs it.
	builder    = "check_system_crontabs"
	shellName  = "SHELL"
	plainShell = "/bin/sh"
	// longestNice bounds the priorities.
	longestNice = 20
	// longestJitter is that of fcron, in seconds.
	longestJitter = 255
)

var (
	errPeriod   = errors.New("runs once in each period of %, which has no equivalent: give it its times")
	errOption   = errors.New("is no option of fcron")
	errValue    = errors.New("has a wrong value")
	errOptions  = errors.New("cannot be read as options of fcron")
	errSome     = errors.New("runs only some of its times")
	errOnce     = errors.New("runs once, and not again until the system starts")
	errResume   = errors.New("runs when the system resumes")
	errInterval = errors.New("has no time between two runs, as 30, 2h or 1d")
	errShift    = errors.New("shifts the hours: use timezone")
)

var (
	// fcronSetting matches a setting of fcron.conf.
	fcronSetting = regexp.MustCompile(`(?m)^\s*(\w+)\s*=\s*(\S+)`)
	// fcronOption matches the first option of a list.
	fcronOption = regexp.MustCompile(`^([A-Za-z0-9]+)(\([^()]*\))?(?:,|$)`)
	// fcronTime matches the first part of a time, as the 1h of 1h30.
	fcronTime = regexp.MustCompile(`^(\d+)([mwdhs]?)`)
	// fcronName matches the name of a variable of fcron.
	fcronName = regexp.MustCompile(`^\w+$`)
)

// fcronOptions are the options of a line of fcron, or those of the lines after one that begins with "!".
type fcronOptions struct {
	lost map[string]bool
	// mailTo gets the output of the jobs, or their user when it is empty.
	user, zone, mailTo      string
	first, delay            time.Duration
	nice                    int
	mail                    Mail
	either, catchUp, failed bool
}

func newOptions() fcronOptions {
	return fcronOptions{
		lost:    map[string]bool{},
		user:    "",
		zone:    "",
		mailTo:  "",
		first:   -1,
		delay:   0,
		nice:    0,
		mail:    MailOutput,
		either:  false,
		catchUp: false,
		failed:  false,
	}
}

// fcronState is what the lines of a table leave for those after them.
type fcronState struct {
	variables map[string]string
	// owner is the user of the table.
	owner   string
	options fcronOptions
}

// Systab is the table that fcron makes of those of the system, and whether it is there: without it, fcron reads none of
// /etc/cron.d.
func Systab(root *fsroot.Root) (string, bool) {
	spool, _ := fcronSettings(unitfile.Text(root, fcronConf))
	name := path.Join(spool, systab+original)
	_, err := root.Stat(name)

	return name, err == nil
}

// fcronSettings are the directory of the tables and the shell of the jobs in content, that of fcron.conf.
func fcronSettings(content string) (string, string) {
	spool, shell := fcronSpool, plainShell

	for _, match := range fcronSetting.FindAllStringSubmatch(content, -1) {
		switch match[1] {
		case "fcrontabs":
			spool = match[2]
		case "shell":
			shell = match[2]
		}
	}

	return spool, shell
}

// fcron reads the tables of fcron: the texts of its spool, and for that of the system those that it is made from.
func (r *reader) fcron() error {
	content, _, err := r.content(fcronConf)
	if err != nil {
		return err
	}

	spool, shell := fcronSettings(content)

	files, err := r.list(spool)
	if err != nil {
		return err
	}

	for _, file := range files {
		owner, found := strings.CutSuffix(file, original)
		if !found {
			continue
		}

		state := &fcronState{variables: map[string]string{}, options: newOptions(), owner: owner}
		if shell != plainShell {
			state.variables[shellName] = shell
		}

		err = r.fcronTables(state, path.Join(spool, file))
		if err != nil {
			return err
		}
	}

	return nil
}

// fcronTables reads the table of a user, or those that make that of the system.
func (r *reader) fcronTables(state *fcronState, name string) error {
	if state.owner != systab {
		return r.fcronTable(state, name)
	}

	state.owner = administrator

	tables, err := r.systemTables()
	if err != nil {
		return err
	}

	for _, item := range tables {
		err = r.fcronTable(state, item)
		if err != nil {
			return err
		}
	}

	return nil
}

// systemTables are the tables that check_system_crontabs puts together, in its order: what one sets holds for those
// after it.
func (r *reader) systemTables() ([]string, error) {
	shared, err := r.list(Dir)
	if err != nil {
		return nil, err
	}

	tables := []string{Main}
	for _, file := range shared {
		tables = append(tables, path.Join(Dir, file))
	}

	// It leaves out the first and the last ones when they are links.
	return slices.DeleteFunc(append(tables, fcronTable), func(name string) bool {
		info, err := r.root.Lstat(name)

		return err == nil && info.Mode()&fs.ModeSymlink != 0 && path.Dir(name) != Dir
	}), nil
}

// fcronTable reads the jobs of a table in the format of fcron.
func (r *reader) fcronTable(state *fcronState, name string) error {
	content, private, err := r.content(name)
	if err != nil {
		return err
	}

	// A line that ends with a backslash goes on in the next one: joined is what it has so far, in so many lines.
	number, lines, joined := 0, 0, ""

	for line := range strings.Lines(content) {
		number++

		line = strings.TrimSuffix(line, "\n")
		if begun, continues := strings.CutSuffix(line, `\`); continues {
			joined += begun
			lines++

			continue
		}

		line, joined = strings.Trim(joined+line, " \t"), ""

		item := Job{
			Variables: nil, Table: name, User: state.owner, Command: "", Input: "", Lost: nil,
			Schedule: Schedule{Times: nil, Zone: "", Every: 0, First: 0, Boot: false}, Delay: 0,
			Line: number - lines, Nice: 0, Mail: MailOutput, CatchUp: false, Private: private, Common: false,
		}

		lines = 0

		found, err := r.fcronLine(state, &item, line)

		switch {
		case err != nil:
			r.problems = append(r.problems, Problem{Where: item.Where(), Text: err.Error()})
		case found && !strings.Contains(item.Command, builder):
			r.jobs = append(r.jobs, item)
		}
	}

	return nil
}

// fcronLine reads a line of a table of fcron, and tells whether it has a job.
func (r *reader) fcronLine(state *fcronState, item *Job, line string) (bool, error) {
	if line == "" {
		return false, nil
	}

	options := state.options
	options.lost = maps.Clone(options.lost)

	var (
		rest string
		err  error
	)

	switch first := line[0]; {
	case first == '#':
		return false, nil
	case first == '!':
		return false, state.options.read(line[1:])
	case first == '%':
		return false, errPeriod
	case first == '@':
		rest, err = item.elapsed(&options, line)
	case first == '&' || first == '*' || first >= '0' && first <= '9':
		rest, err = item.fixed(&options, line)
	default:
		return false, state.assign(line)
	}

	if err == nil {
		err = r.complete(state, item, &options, rest)
	}

	return err == nil, err
}

// complete gives the job its command, which is the rest of its line, and what the options tell of it.
func (r *reader) complete(state *fcronState, item *Job, options *fcronOptions, rest string) error {
	// Only root runs jobs as another user, whose name goes before the command.
	word, command := cut(rest)
	if state.owner == administrator && command != "" && r.accounts[word] {
		options.user, rest = word, command
	}

	if rest == "" {
		return errCommand
	}

	item.Command, item.Variables = rest, maps.Clone(state.variables)
	item.User = cmp.Or(options.user, item.User)
	item.Schedule.Zone, item.Nice, item.Delay = options.zone, options.nice, options.delay
	item.CatchUp, item.Lost = options.catchUp, sortedNames(options.lost)
	item.Mail = options.mail

	if options.failed && item.Mail == MailOutput {
		item.Mail = MailFailure
	}

	if options.mailTo != "" {
		item.Variables[mailTo] = options.mailTo
	}

	return nil
}

// assign takes a line that sets a variable.
func (s *fcronState) assign(line string) error {
	name, value, sets := assign(line)

	switch {
	case !sets || !fcronName.MatchString(name):
		return errShort
	case name == mailTo:
		s.options.address(value)

		return nil
	case name == "USER", name == "LOGNAME":
		// fcron ignores them.
		return nil
	}

	s.variables[name] = value

	return nil
}

// fixed reads the times of a line, with the options that "&" begins.
func (j *Job) fixed(options *fcronOptions, line string) (string, error) {
	j.Common = line[0] != '&'

	if text, found := strings.CutPrefix(line, "&"); found {
		word, rest := cut(text)

		switch {
		case word == "":
		case word[0] >= '0' && word[0] <= '9':
			return "", errSome
		default:
			err := options.read(word)
			if err != nil {
				return "", err
			}
		}

		line = rest
	}

	words, rest := cutTimes(line)
	if words[fieldCount-1] == "" {
		return "", errShort
	}

	times, err := parseTimes(words, false)
	if err != nil {
		return "", err
	}

	if options.either {
		times.either()
	}

	j.Schedule.Times = times

	return rest, nil
}

// elapsed reads a line that begins with "@": a word such as @daily, or the time between two runs, with the one before
// the first run or the options in front of it.
func (j *Job) elapsed(options *fcronOptions, line string) (string, error) {
	word, rest := cut(line)

	schedule, known := shortcut(word)
	if known {
		j.Schedule, j.Common = schedule, true

		return rest, nil
	}

	if word == "@resume" {
		return "", errResume
	}

	word = word[1:]

	switch {
	case word == "":
	case word[0] >= '0' && word[0] <= '9':
		first, err := elapsedTime(word)
		if err != nil {
			return "", err
		}

		options.first = first
	default:
		err := options.read(word)
		if err != nil {
			return "", err
		}
	}

	word, rest = cut(rest)

	every, err := elapsedTime(word)
	if err != nil || every == 0 {
		return "", errInterval
	}

	first := options.first
	if first < 0 {
		first = every
	}

	j.Schedule = Schedule{Times: nil, Zone: "", Every: every, First: first, Boot: false}

	return rest, nil
}

// elapsedTime reads a time as 30, which are minutes, or 1h30, with m for months of 28 days, w, d, h and s.
func elapsedTime(text string) (time.Duration, error) {
	const (
		day   = 24 * time.Hour
		week  = 7 * day
		month = 4 * week
		// longest is far above any job, and below what a Duration holds.
		longest = 10 * 365 * day
	)

	units := map[string]time.Duration{
		"": time.Minute, "s": time.Second, "h": time.Hour, "d": day, "w": week, "m": month,
	}

	var total time.Duration

	for text != "" {
		match := fcronTime.FindStringSubmatch(text)
		if match == nil {
			return 0, errInterval
		}

		number, err := strconv.Atoi(match[1])
		if err != nil || number > int(longest/units[match[2]]) || total > longest {
			return 0, errInterval
		}

		// Only the last number may do without its unit.
		if match[2] == "" && len(match[0]) < len(text) {
			return 0, errInterval
		}

		total += time.Duration(number) * units[match[2]]
		text = text[len(match[0]):]
	}

	return total, nil
}

// read takes a list of options, as mail(false),nice(10).
func (o *fcronOptions) read(text string) error {
	text = strings.TrimSpace(text)
	for text != "" {
		match := fcronOption.FindStringSubmatch(text)
		if match == nil {
			return fmt.Errorf("%s %w", text, errOptions)
		}

		err := o.set(match[1], strings.Trim(match[2], "()"), match[2] != "")
		if err != nil {
			return fmt.Errorf("%s %w", match[1]+match[2], err)
		}

		text = text[len(match[0]):]
	}

	return nil
}

// set takes an option with its value, and given tells whether it has one: without it, those that are true or false are
// true.
func (o *fcronOptions) set(name, value string, given bool) error {
	switch name {
	case "timezone":
		o.zone = value
	case "tzdiff":
		if value != "0" {
			return errShift
		}
	case "runas":
		o.user = value
	case "mailto":
		o.address(value)
	case "f", "first", "n", "nice", "jitter", "r", "runfreq":
		return o.number(name, value)
	// They only qualify others, or tell what goes to the log.
	case "serialonce", "lavgonce", "lavgand", "lavgor", "u", "until", "strict", "noticenotrun", "nolog", "stdout",
		"rebootreset", "random", "volatile", "mailfrom":
	case "lavg", "lavg1", "lavg5", "lavg15":
		delete(o.lost, "lavg")

		if strings.Trim(value, "0,.") != "" {
			o.lost["lavg"] = true
		}
	default:
		return o.flag(name, value, given)
	}

	return nil
}

// address takes who gets the output of the jobs: nobody, when it is empty.
func (o *fcronOptions) address(value string) {
	o.mail, o.mailTo = MailOutput, value
	if value == "" {
		o.mail = MailNever
	}
}

// number takes an option whose value is a number or a time.
func (o *fcronOptions) number(name, value string) error {
	if name == "f" || name == "first" {
		first, err := elapsedTime(value)
		o.first = first

		return err
	}

	number, err := strconv.Atoi(value)
	if err != nil {
		return errValue
	}

	switch name {
	case "n", "nice":
		if number < -longestNice || number > longestNice {
			return errValue
		}

		o.nice = number
	case "jitter":
		if number < 0 || number > longestJitter {
			return errValue
		}

		o.delay = time.Duration(number) * time.Second
	default:
		if number > 1 {
			return errSome
		}
	}

	return nil
}

// flag takes an option that is true or false.
func (o *fcronOptions) flag(name, value string, given bool) error {
	chosen := !given || slices.Contains([]string{"1", "true", "yes"}, value)
	if !chosen && !slices.Contains([]string{"0", "false", "no"}, value) {
		return errValue
	}

	switch name {
	case "m", "mail":
		o.mail = MailOutput
		if !chosen {
			o.mail = MailNever
		}
	case "erroronlymail":
		o.failed = chosen
	case "b", "bootrun":
		o.catchUp = chosen
	case "dayor":
		o.either = chosen
	case "dayand":
		o.either = !chosen
	case "runonce":
		if chosen {
			return errOnce
		}
	case "reset":
		if chosen {
			*o = newOptions()
		}
	default:
		return o.lose(name, chosen)
	}

	return nil
}

// lose records whether the job has the option called name, which no other cron has.
func (o *fcronOptions) lose(name string, chosen bool) error {
	if name == "s" {
		name = "serial"
	}

	if !slices.Contains([]string{"serial", "exesev", "forcemail", "runatreboot", "runatresume"}, name) {
		return errOption
	}

	delete(o.lost, name)

	if chosen {
		o.lost[name] = true
	}

	return nil
}
