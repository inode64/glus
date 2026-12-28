package crontab

import (
	"bytes"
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
)

const (
	// Main is the table of the system.
	Main = "/etc/crontab"
	// Dir is the directory of the tables of the packages.
	Dir = "/etc/cron.d"
	// Users holds a table for each user, called as the user.
	Users = "/var/spool/cron/crontabs"

	// Administrator is the owner of the tables of the system.
	Administrator = "root"
	// PlainShell runs the jobs of a table that sets no other.
	PlainShell = "/bin/sh"

	// readable is the bit of the mode of a file that everyone may read.
	readable = 0o004
)

// The variables of a table that tell the crons how to run its jobs.
const (
	ShellVariable = "SHELL"
	HomeVariable  = "HOME"
	// MailVariable is who gets the output of the jobs, nobody when it is empty.
	MailVariable = "MAILTO"
	// ZoneVariable is the time zone of the schedules.
	ZoneVariable = "CRON_TZ"
	// DelayVariable is the longest random wait before each job, in minutes.
	DelayVariable = "RANDOM_DELAY"
)

// The longest random waits before a job: that of RANDOM_DELAY in cronie, and that of the jitter of fcron.
const (
	LongestDelay  = 24 * time.Hour
	LongestJitter = 255 * time.Second
)

var (
	errCommand  = errors.New("has no command")
	errShort    = errors.New("is no schedule with a command, nor sets a variable")
	errWeek     = errors.New("dcron takes both days as a week of the month, as in the second Monday")
	errDcron    = errors.New("sets AFTER= or FREQ=, which only dcron has")
	errVariable = errors.New("sets a variable, which dcron does not take")
	errNumber   = errors.New(DelayVariable + " is no number of minutes")
	errSixth    = errors.New("has a * after the five fields of the times")
	errDash     = errors.New("begins its command with an option that cronie does not have")
	errName     = errors.New("needs ID= for dcron to run it")
	errLast     = errors.New("is the last line and has no end of line, so cron ignores it")
	errOwner    = errors.New("is in a table whose user is not in /etc/passwd")
	errUser     = errors.New("runs its command as a user who is not in /etc/passwd")
	errMode     = errors.New("is in a table that cron ignores for its mode")
)

// assignment matches a line that sets a variable. The quotes of a value hold it whole: cron takes no other.
var assignment = regexp.MustCompile(
	`^("[^"]*"|'[^']*'|[^\s=]+)\s*=\s*("[^"]*"|'[^']*'|[^"'\s].*?|)\s*$`,
)

// debianName matches the files of /etc/cron.d that the cron of Debian reads.
var debianName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// cronieBackup matches the files that cronie takes for backups.
var cronieBackup = regexp.MustCompile(`^#|~$|\.rpm(save|orig|new)$`)

// escapes match what a backslash keeps in a command, and the "%" that ends it.
var escapes = regexp.MustCompile(`\\.|%`)

// Mail tells when cron mails the output of a job.
type Mail uint8

const (
	// MailOutput mails what the job writes.
	MailOutput Mail = iota
	// MailFailure mails it only when the job fails.
	MailFailure
	// MailNever mails nothing.
	MailNever
)

// Job is a job of a table.
type Job struct {
	// Variables are those that the table sets for the job.
	Variables map[string]string
	// Table and Line tell where the job is.
	Table, User, Command string
	// Input is what cron gives to the command on its standard input.
	Input string
	// Private is the table that not every user may read and that tells something of the job, or empty.
	Private string
	// Lost are the options of the job that only its cron has.
	Lost     []string
	Schedule Schedule
	// Delay is the longest random wait before the job.
	Delay time.Duration
	Line  int
	Nice  int
	Mail  Mail
	// CatchUp runs the job as soon as the system starts, when it was off at its time.
	CatchUp bool
}

// Where is the place of the job, as FILE:LINE.
func (j *Job) Where() string { return j.Table + ":" + strconv.Itoa(j.Line) }

// Problem is a line of a table that glus cannot follow.
type Problem struct {
	Where, Text string
}

// table is a file with jobs.
type table struct {
	name string
	// user runs its jobs, and named tells that each line names the user after the times.
	user  string
	named bool
}

// reader reads the tables of a cron.
type reader struct {
	root *fsroot.Root
	// cron is the name of the cron, and accounts the users of the system.
	cron     string
	accounts map[string]bool
	jobs     []Job
	problems []Problem
}

// Read reads the jobs of the tables of the cron called name, and the lines that glus cannot follow. A table that cannot
// be read is an error, since its jobs would be missing.
func Read(root *fsroot.Root, name string) ([]Job, []Problem, error) {
	work := &reader{root: root, cron: name, accounts: accounts(root), jobs: nil, problems: nil}

	if name == Fcron {
		err := work.fcron()

		return work.jobs, work.problems, err
	}

	tables := []table{}
	if name != Dcron {
		tables = append(tables, table{name: Main, user: "", named: true})
	}

	shared, err := work.list(Dir)
	if err != nil {
		return nil, nil, err
	}

	for _, file := range shared {
		if reads(name, file) {
			tables = append(tables, table{name: path.Join(Dir, file), user: Administrator, named: name != Dcron})
		}
	}

	own, err := work.list(Users)
	if err != nil {
		return nil, nil, err
	}

	for _, file := range own {
		if work.owned(file) {
			tables = append(tables, table{name: path.Join(Users, file), user: file, named: false})
		}
	}

	for _, item := range tables {
		err = work.table(item)
		if err != nil {
			return nil, nil, err
		}
	}

	return work.jobs, work.problems, nil
}

// owned tells whether the cron reads the file of Users, which is called as its user.
func (r *reader) owned(file string) bool {
	// No user is called as the backup of a table.
	if cronieBackup.MatchString(file) {
		return false
	}

	// dcron and systemd-cron pass over a ".", and crontab may leave there a table that it did not finish.
	if strings.Contains(file, ".") && (r.cron != Cronie && r.cron != Vixie || strings.HasPrefix(file, "tmp.")) {
		return false
	}

	if !r.accounts[file] {
		// It may be a copy of a table or that of an account that is gone, which cron ignores, or that of a user of the
		// network.
		r.problems = append(r.problems, Problem{Where: path.Join(Users, file) + ":1", Text: errOwner.Error()})
	}

	return r.accounts[file]
}

// accounts are the users of the system.
func accounts(root *fsroot.Root) map[string]bool {
	names := map[string]bool{Administrator: true}

	content, err := root.ReadFile("/etc/passwd")
	if err != nil {
		return names
	}

	for line := range bytes.Lines(content) {
		name, _, _ := strings.Cut(string(line), ":")
		names[name] = true
	}

	return names
}

// reads tells whether the cron called name reads the file of /etc/cron.d.
func reads(name, file string) bool {
	switch name {
	case Vixie:
		return debianName.MatchString(file)
	case Dcron:
		return !strings.Contains(file, ".")
	case Cronie:
		return !cronieBackup.MatchString(file)
	case Fcron:
		return !strings.HasSuffix(file, "~")
	default:
		return !strings.Contains(file, "~") && !strings.Contains(file, ".rpm") && !strings.Contains(file, ".dpkg-")
	}
}

// list are the files of dir that are not hidden, sorted. A directory that is not there has none.
func (r *reader) list(dir string) ([]string, error) {
	entries, err := r.root.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var names []string

	for _, entry := range entries {
		name := entry.Name()

		info, err := r.root.Stat(path.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}

		if err == nil && info.Mode().IsRegular() && !strings.HasPrefix(name, ".") {
			names = append(names, name)
		}
	}

	return names, nil
}

// content is the text of the file name, and its name again when not every user may read it. A file that is not there is
// empty.
func (r *reader) content(name string) (string, string, error) {
	info, err := r.root.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", nil
	}

	if err != nil {
		return "", "", err
	}

	content, err := r.root.ReadFile(name)
	if err != nil {
		return "", "", err
	}

	if info.Mode()&readable == 0 {
		return string(content), name, nil
	}

	return string(content), "", nil
}

// table reads the jobs of a table of a cron other than fcron.
func (r *reader) table(from table) error {
	content, private, err := r.content(from.name)
	if err != nil {
		return err
	}

	variables := map[string]string{}
	number, before, told := 0, len(r.jobs), len(r.problems)

	for text := range strings.Lines(content) {
		number++

		line := strings.Trim(text, " \t\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		sets := r.sets(variables, line)
		item := Job{
			Variables: maps.Clone(variables), Table: from.name, User: from.user, Command: "", Input: "", Lost: nil,
			Schedule: Schedule{Times: nil, Zone: r.zone(variables), Every: 0, First: 0, Boot: false}, Delay: 0,
			Line: number, Nice: 0, Mail: MailOutput, CatchUp: false, Private: private,
		}

		if !sets {
			err = r.line(&item, line, from.named)
		}

		if err == nil && !strings.HasSuffix(text, "\n") && (r.cron == Vixie || r.cron == Cronie && !sets) {
			err = errLast
		}

		switch {
		case err != nil:
			r.problems = append(r.problems, Problem{Where: item.Where(), Text: err.Error()})
			err = nil
		case !sets:
			r.jobs = append(r.jobs, item)
		}
	}

	return r.ignore(from, before, told)
}

// ignore drops the jobs of the table from, which are those from the number before on, when its cron takes none of it:
// that of Debian after a wrong line, as the problems from the number told on, and most of them for its mode.
func (r *reader) ignore(from table, before, told int) error {
	if r.cron == Vixie && len(r.problems) > told {
		r.jobs = r.jobs[:before]

		for index := range r.problems[told:] {
			r.problems[told+index].Text += ": cron ignores the whole table"
		}
	}

	if len(r.jobs) == before {
		return nil
	}

	info, err := r.root.Stat(from.name)
	if err != nil {
		return err
	}

	if r.refuses(info.Mode().Perm(), path.Dir(from.name) == Users) {
		r.jobs = r.jobs[:before]
		r.problems = append(r.problems, Problem{Where: from.name + ":1", Text: errMode.Error()})
	}

	return nil
}

// refuses tells whether the cron ignores a table with the mode, that of a user or one of the system.
func (r *reader) refuses(mode fs.FileMode, own bool) bool {
	const (
		private  = 0o600
		others   = 0o022
		readOnly = 0o400
		// besides are the bits that cronie looks at.
		besides = 0o533
	)

	switch {
	case r.cron == Cronie:
		return mode&besides != readOnly
	case r.cron == Vixie && own:
		return mode != private
	default:
		return r.cron == Vixie && mode&others != 0
	}
}

// sets takes a line that sets a variable, which dcron does not have, and tells whether it is one.
func (r *reader) sets(variables map[string]string, line string) bool {
	name, value, sets := assign(line)
	if !sets || r.cron == Dcron {
		return false
	}

	// cron gives these two to a job by itself.
	if name != "LOGNAME" && name != "USER" {
		variables[name] = value
	}

	return true
}

// zone is the time zone of the times, which the cron of Debian does not take from the table.
func (r *reader) zone(variables map[string]string) string {
	if r.cron == Vixie {
		return ""
	}

	return variables[ZoneVariable]
}

// assign reads a line that sets a variable.
func assign(line string) (string, string, bool) {
	match := assignment.FindStringSubmatch(line)
	if match == nil {
		return "", "", false
	}

	return unquoted(match[1]), unquoted(match[2]), true
}

// unquoted is text without the quotes around it.
func unquoted(text string) string {
	if len(text) > 1 && (text[0] == '"' || text[0] == '\'') && text[len(text)-1] == text[0] {
		return text[1 : len(text)-1]
	}

	return text
}

// cut separates the first word of text from the rest.
func cut(text string) (string, string) {
	end := strings.IndexAny(text, " \t")
	if end < 0 {
		return text, ""
	}

	return text[:end], strings.TrimLeft(text[end:], " \t")
}

// cutTimes separates the five fields of the times from the rest of the line.
func cutTimes(line string) ([]string, string) {
	words := make([]string, 0, fieldCount)

	for range fieldCount {
		var word string

		word, line = cut(line)
		words = append(words, word)
	}

	return words, line
}

// line reads a line with a job.
func (r *reader) line(item *Job, line string, named bool) error {
	if r.cron == Cronie && (named || item.User == Administrator) {
		// It asks for no line in the log.
		line = strings.TrimPrefix(line, "-")
	}

	rest, err := r.schedule(item, line)
	if err != nil {
		return err
	}

	if (r.cron == Cronie || r.cron == Vixie) && strings.HasPrefix(rest, "*") {
		return errSixth
	}

	if named {
		item.User, rest = cut(rest)
		if !r.accounts[item.User] {
			return errUser
		}
	}

	rest, err = r.options(item, rest)
	if err != nil {
		return err
	}

	item.Command = rest
	if r.cron != Dcron {
		item.Command, item.Input = r.input(rest)
	}

	if strings.TrimSpace(item.Command) == "" {
		return errCommand
	}

	if value, set := item.Variables[MailVariable]; set && value == "" {
		item.Mail = MailNever
	}

	return r.delay(item)
}

// options takes what the cron reads between the times and the command.
func (r *reader) options(item *Job, rest string) (string, error) {
	switch r.cron {
	case Cronie:
		word, command := cut(rest)
		if word == "-n" {
			rest, item.Mail = command, MailFailure
		}

		if strings.HasPrefix(rest, "-") {
			return "", errDash
		}
	case Dcron:
		if item.CatchUp && !strings.HasPrefix(rest, "ID=") {
			return "", errName
		}

		return dcronTags(rest)
	}

	return rest, nil
}

// word reads a line that begins with a word as @daily, and returns the rest of the line.
func (r *reader) word(item *Job, line string) (string, error) {
	word, rest := cut(line)
	if r.cron == SystemdCron {
		word = strings.ToLower(word)
	}

	schedule, known := shortcut(word)
	if !known || r.cron == Dcron && (word == "@midnight" || word == "@annually") {
		return "", errShort
	}

	schedule.Zone = item.Schedule.Zone
	item.Schedule = schedule
	// dcron keeps when it last ran such a job, and runs it as soon as it can.
	item.CatchUp = r.cron == Dcron && !schedule.Boot

	return rest, nil
}

// schedule reads when the job of line runs, and returns the rest of the line.
func (r *reader) schedule(item *Job, line string) (string, error) {
	if strings.HasPrefix(line, "@") {
		return r.word(item, line)
	}

	words, rest := cutTimes(line)
	if words[fieldCount-1] == "" || strings.IndexAny(words[0], "*0123456789") != 0 {
		if _, _, sets := assign(line); sets {
			return "", errVariable
		}

		return "", errShort
	}

	times, err := parseTimes(words, r.cron != Dcron)
	if err != nil {
		return "", err
	}

	limited := times.Days != dayField().all() && times.Weekdays != everyWeekday

	switch {
	case r.cron == Dcron && limited:
		return "", errWeek
	// The crons that come from that of Vixie look at how the fields begin, and not at what they hold.
	case (r.cron == Cronie || r.cron == Vixie) && words[dayIndex][0] != '*' && words[weekdayIndex][0] != '*':
		times.either()
	}

	item.Schedule.Times = times

	return rest, nil
}

// dcronTags takes the name of the job out of the command of dcron.
func dcronTags(command string) (string, error) {
	word, rest := cut(command)

	switch {
	case strings.HasPrefix(word, "ID="):
		return dcronTags(rest)
	case strings.HasPrefix(word, "AFTER="), strings.HasPrefix(word, "FREQ="):
		return "", errDcron
	default:
		return command, nil
	}
}

// input separates the command from its standard input, which begins at the first "%" without a backslash, where each
// other one ends a line.
func (r *reader) input(text string) (string, string) {
	end := len(text)

	for _, found := range escapes.FindAllStringIndex(text, -1) {
		if text[found[0]] == '%' {
			end = found[0]

			break
		}
	}

	command, rest := text[:end], strings.TrimPrefix(text[end:], "%")

	// The cron of Debian also takes a backslash out of two.
	pair := `\\`
	if r.cron == Vixie {
		pair = `\`
	}

	rest = strings.NewReplacer(`\%`, "%", "%", "\n").Replace(rest)
	if rest != "" && !strings.HasSuffix(rest, "\n") {
		rest += "\n"
	}

	return strings.NewReplacer(`\\`, pair, `\%`, "%").Replace(command), rest
}

// delay reads the random wait that cronie and systemd-cron give to the jobs of a table.
func (r *reader) delay(item *Job) error {
	if r.cron != Cronie && r.cron != SystemdCron {
		return nil
	}

	minutes, err := strconv.Atoi(cmp.Or(item.Variables[DelayVariable], "0"))
	if err != nil || minutes < 0 || minutes > int(LongestDelay/time.Minute) {
		return fmt.Errorf("%w: %s", errNumber, item.Variables[DelayVariable])
	}

	// A job for the start of the system does not wait.
	if !item.Schedule.Boot {
		item.Delay = time.Duration(minutes) * time.Minute
	}

	return nil
}

// sortedNames are the names of a set, in order.
func sortedNames(set map[string]bool) []string { return slices.Sorted(maps.Keys(set)) }
