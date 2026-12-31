package cron2systemdcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	timersWants = initsys.Units + "/timers.target.wants"
	day         = 24 * time.Hour
)

// conversion is a run of glus cron2systemd.
type conversion struct {
	root           *fsroot.Root
	opts           *options
	stdout, stderr io.Writer
	// cron is the name of the cron whose jobs it converts.
	cron string
}

// plan is what the conversion does, and what is in its way.
type plan struct {
	timers []timer
	// kept are the jobs whose tables systemd-cron reads.
	kept []crontab.Job
	// twice are the places of the jobs with a timer whose lines systemd-cron runs too.
	twice []string
	// links start the cron with systemd: the conversion removes them.
	links []string
	// running are the processes of the cron under systemd: the daemon, and its jobs.
	running         []string
	blockers, notes []migration.Remark
	// mails tells whether systemd-cron can mail the output of the services.
	mails bool
}

func (c *conversion) run(ctx context.Context) int {
	todo, err := c.plan()
	if err != nil {
		return cli.Fail(c.stderr, command, err, cli.ExitIncomplete)
	}

	status, goesOn := migration.Plan{
		Text: c.text(todo), Blockers: todo.blockers, Empty: len(todo.timers)+len(todo.kept) == 0,
		Pretend: c.opts.pretend,
	}.Tell(c.stdout)
	if !goesOn {
		return status
	}

	err = c.write(todo)
	if err == nil && initsys.Systemd(c.root) {
		err = c.start(ctx, todo)
	}

	if err == nil {
		// Nothing starts the cron from now on.
		err = migration.Disable(c.root, c.cron, todo.links)
	}

	if err != nil {
		return cli.Fail(c.stderr, command, err, migration.ExitBlocked)
	}

	return cli.Write(c.stdout, c.ending(todo), cli.ExitOK)
}

// plan reads the tables of the cron and tells what the conversion does.
func (c *conversion) plan() (*plan, error) {
	jobs, problems, err := crontab.Read(c.root, c.cron)
	if err != nil {
		return nil, fmt.Errorf("read the tables of %s: %w", c.cron, err)
	}

	skipped := map[string]bool{}
	skips := func(where string) bool {
		if c.opts.skip[where] {
			skipped[where] = true
		}

		return c.opts.skip[where]
	}

	jobs = slices.DeleteFunc(jobs, func(job crontab.Job) bool { return skips(job.Where()) })
	problems = slices.DeleteFunc(problems, func(item crontab.Problem) bool { return skips(item.Where) })

	jobs, kept, twice, err := c.divide(jobs)
	if err != nil {
		return nil, err
	}

	list, err := timers(c.root, c.cron, jobs, kept)
	if err != nil {
		return nil, err
	}

	_, mails := unitfile.Find(c.root, strings.Replace(mailer, "@", "@job", 1))
	todo := &plan{
		timers:   list,
		kept:     kept,
		twice:    twice,
		links:    unitfile.Links(c.root, initsys.Units, c.cron+unitfile.ServiceSuffix),
		mails:    mails,
		running:  c.running(),
		blockers: nil,
		notes:    nil,
	}

	todo.blockers = c.blockers(todo, problems)
	todo.notes = c.notes(todo, skipped)

	return todo, nil
}

// divide separates the jobs that need a timer from those that systemd-cron runs, when it starts with the system: those
// that it reads in the same line and in the same way. The last ones are the places of those that it reads in another
// way and runs too.
func (c *conversion) divide(jobs []crontab.Job) ([]crontab.Job, []crontab.Job, []string, error) {
	if !slices.Contains(unitfile.Enabled(c.root), crontab.Target) {
		return jobs, nil, nil, nil
	}

	own, _, err := crontab.Read(c.root, crontab.SystemdCron)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read the tables of %s: %w", crontab.SystemdCron, err)
	}

	runs := map[string]*crontab.Job{}

	for index := range own {
		// It passes over a table of /etc/cron.d when a timer is called as it.
		file, _ := unitfile.File(c.root, path.Base(own[index].Table)+unitfile.TimerSuffix)
		if file == "" || path.Dir(own[index].Table) != crontab.Dir {
			runs[own[index].Where()] = &own[index]
		}
	}

	var (
		others, kept []crontab.Job
		twice        []string
	)

	for index := range jobs {
		job := &jobs[index]
		other, found := runs[job.Where()]

		if found && other.User == job.User && sameCommand(other.Command, job.Command) &&
			other.Schedule.Equal(job.Schedule) && other.Delay == job.Delay {
			kept = append(kept, *job)

			continue
		}

		if found {
			twice = append(twice, job.Where())
		}

		others = append(others, *job)
	}

	return others, kept, twice, nil
}

// sameCommand tells whether systemd-cron runs the command of a cron. fcron and dcron leave the backslash before a "%",
// which their shell drops, and systemd-cron drops it itself.
func sameCommand(ofSystemdCron, command string) bool {
	return ofSystemdCron == command || ofSystemdCron == strings.ReplaceAll(command, `\%`, "%")
}

// refusal tells why systemd would not load the units of the timer, or is empty.
func (c *conversion) refusal(item *timer) string {
	switch {
	case !crontab.HasZone(c.root, item.Schedule.Zone):
		return "the time zone " + item.Schedule.Zone + " is not in " + crontab.Zones
	case !utf8.ValidString(item.service(false) + item.secrets()):
		return "it has characters that are not in UTF-8"
	default:
		return ""
	}
}

// blockers are what keeps the conversion from starting.
func (c *conversion) blockers(todo *plan, problems []crontab.Problem) []migration.Remark {
	var inputs, busy, refused []string

	unread := make([]string, 0, len(problems))
	for _, item := range problems {
		unread = append(unread, item.Where+": "+item.Text)
	}

	for _, item := range todo.timers {
		if item.hidden && item.Input != "" {
			inputs = append(inputs, item.Where())
		}

		if text := c.refusal(&item); text != "" {
			refused = append(refused, item.Where()+": "+text)
		}
	}

	if len(todo.running) > 1 {
		busy = todo.running
	}

	return migration.Remarks(
		migration.Remark{
			Text:  "Lines that glus cannot follow: write their timers, or leave them without one with --skip",
			Items: unread,
		},
		migration.Remark{Text: "Jobs that systemd cannot run: change them, or use --skip", Items: refused},
		migration.Remark{
			Text:  "Jobs that systemd-cron also runs, in another way: change them, or leave them to it with --skip",
			Items: todo.twice,
		},
		migration.Remark{
			Text:  "Jobs that read what follows a % and that not every user may see: put it in a file, or use --skip",
			Items: inputs,
		},
		migration.Remark{
			Text:  "Jobs that " + c.cron + " runs now, which may end with it: wait for them",
			Items: busy,
		},
	)
}

// notes tell what differs between the jobs and their timers.
func (c *conversion) notes(todo *plan, skipped map[string]bool) []migration.Remark {
	var lost, mailed, long, repeated, missing []string

	for _, item := range todo.timers {
		if len(item.Lost) > 0 {
			lost = append(lost, item.Where()+": "+strings.Join(item.Lost, ", "))
		}

		if !todo.mails && item.Mail != crontab.MailNever {
			mailed = append(mailed, item.unit())
		}

		if item.Schedule.Every >= day {
			long = append(long, item.unit())
		}
	}

	for index := range todo.kept {
		if strings.Contains(todo.kept[index].Command, "run-crons") {
			repeated = append(repeated, todo.kept[index].Where())
		}
	}

	for where := range c.opts.skip {
		if !skipped[where] {
			missing = append(missing, where)
		}
	}

	slices.Sort(missing)

	return migration.Remarks(
		migration.Remark{Text: "Lines of --skip that have no job", Items: missing},
		migration.Remark{Text: "Options of " + c.cron + " that a timer does not have, and are lost", Items: lost},
		migration.Remark{
			Text: "Jobs whose output cron mailed, and that only goes to the journal: with sys-process/systemd-cron " +
				"installed, glus has it mailed",
			Items: mailed,
		},
		migration.Remark{
			Text:  "Jobs that count the time that the system is on: each start of the system begins it again",
			Items: long,
		},
		migration.Remark{
			Text:  "Lines that run the scripts of /etc/cron.hourly and the like, as systemd-cron does by itself: remove them",
			Items: repeated,
		},
		migration.Remark{Text: "Timers that glus wrote for jobs that are in no table now", Items: c.leftovers(todo)},
	)
}

// leftovers are the enabled timers of an earlier conversion that this one does not write.
func (c *conversion) leftovers(todo *plan) []string {
	enabled := unitfile.Enabled(c.root)
	if len(enabled) == 0 {
		return enabled
	}

	current := make(map[string]bool, len(todo.timers))
	for _, item := range todo.timers {
		current[item.unit()] = true
	}

	return slices.DeleteFunc(enabled, func(name string) bool {
		return current[name] ||
			!strings.HasPrefix(unitfile.Text(c.root, path.Join(initsys.Units, name)), crontab.Written)
	})
}

// running are the processes in the service of the cron, each with its number and its command.
func (c *conversion) running() []string {
	entries, err := c.root.ReadDir("/proc")
	if err != nil {
		return nil
	}

	var found []string

	for _, entry := range entries {
		dir := path.Join("/proc", entry.Name())

		_, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		// A process may end meanwhile.
		groups, err := c.root.ReadFile(path.Join(dir, "cgroup"))
		if err != nil || !bytes.Contains(append(groups, '\n'), []byte("/"+c.cron+unitfile.ServiceSuffix+"\n")) {
			continue
		}

		name, err := c.root.ReadFile(path.Join(dir, "comm"))
		if err == nil {
			found = append(found, entry.Name()+" "+strings.TrimSpace(string(name)))
		}
	}

	return found
}

// text words the plan.
func (c *conversion) text(todo *plan) string {
	lines := []string{"Cron: " + c.cron}

	if len(todo.timers) > 0 {
		lines = append(lines, "Timers to write in "+initsys.Units+", with their services:")
	}

	for _, item := range todo.timers {
		lines = append(lines, "  "+cli.Quote(item.words()))
	}

	if len(todo.kept) > 0 {
		lines = append(lines, "systemd-cron runs "+cli.Plural(len(todo.kept), "job", "jobs")+
			" of the tables that it reads, which stay with it")
	}

	lines = append(lines, migration.Lines("In the way: ", todo.blockers)...)
	lines = append(lines, migration.Lines("Note: ", todo.notes)...)

	return strings.Join(lines, "\n") + "\n"
}

// write writes the units of the timers, and the links that start them with systemd.
func (c *conversion) write(todo *plan) error {
	err := migration.MakeDir(c.root, timersWants)
	if err != nil {
		return err
	}

	// The root caches directories that may have been missing when the plan was made.
	fresh, err := fsroot.New(c.root.Dir())
	if err != nil {
		return err
	}

	c.root = fresh

	for _, item := range todo.timers {
		err = c.writeUnits(&item, todo.mails)
		if err != nil {
			return fmt.Errorf("write %s: %w", item.unit(), err)
		}
	}

	return nil
}

func (c *conversion) writeUnits(item *timer, mails bool) error {
	// Another service or environment file may have taken the name since the plan.
	previous, err := item.checkName(c.root)
	if err != nil {
		return err
	}

	if item.hidden {
		err = migration.WriteFile(c.root, item.file(envSuffix), item.secrets(), item.Private)
	}

	if err == nil {
		err = migration.WriteFile(c.root, item.file(unitfile.ServiceSuffix), item.service(mails), "")
	}

	if err == nil && !item.hidden && previous != "" {
		// The old service needs its command until the new service is in place.
		err = os.Remove(c.root.Host(previous))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}

	if err == nil {
		err = migration.WriteFile(c.root, item.file(unitfile.TimerSuffix), item.timer(), "")
	}

	if err != nil {
		return err
	}

	return migration.Relink(c.root, path.Join(timersWants, item.unit()), item.file(unitfile.TimerSuffix))
}

// start has systemd read the units, start the timers and stop the cron, in this order: a job may run twice if its time
// comes in between, and never be lost. A timer for the start of the system would run its job now, so it waits for the
// next one.
func (c *conversion) start(ctx context.Context, todo *plan) error {
	names := []string{"restart"}

	for _, item := range todo.timers {
		if !item.Schedule.Boot {
			names = append(names, item.unit())
		}
	}

	steps := [][]string{{"daemon-reload"}}
	if len(names) > 1 {
		steps = append(steps, names)
	}

	if len(todo.running) > 0 {
		steps = append(steps, []string{"stop", c.cron + unitfile.ServiceSuffix})
	}

	return migration.Systemctl(ctx, c.opts.systemctl, c.stderr, steps...)
}

// ending tells who runs the jobs from now on.
func (c *conversion) ending(todo *plan) string {
	count := cli.Plural(len(todo.timers), "timer runs its job", "timers run their jobs")
	if len(todo.timers) == 0 {
		count = "systemd-cron runs the jobs"
	}

	if initsys.Systemd(c.root) {
		return count + " now, and systemd does not start " + c.cron + "\n"
	}

	return count + " once systemd starts the system; until then, " + c.cron + " goes on\n"
}
