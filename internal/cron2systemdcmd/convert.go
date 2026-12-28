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

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	blockedText = "Nothing changed: solve what is in the way first\n"
	pretendText = "Nothing changed: --pretend only tells\n"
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

	status := cli.Write(c.stdout, c.text(todo), cli.ExitOK)

	switch {
	case status != cli.ExitOK:
		return status
	case len(todo.blockers) > 0 && c.opts.pretend:
		return cli.Write(c.stdout, pretendText, exitBlocked)
	case len(todo.blockers) > 0:
		return cli.Write(c.stdout, blockedText, exitBlocked)
	case len(todo.timers)+len(todo.kept) == 0:
		return cli.Write(c.stdout, "Nothing to convert\n", cli.ExitOK)
	case c.opts.pretend:
		return cli.Write(c.stdout, pretendText, cli.ExitOK)
	}

	err = c.write(todo)
	if err == nil && initsys.Systemd(c.root) {
		err = c.start(ctx, todo)
	}

	if err == nil {
		err = c.disable(todo)
	}

	if err != nil {
		return cli.Fail(c.stderr, command, err, exitBlocked)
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

	var kept []crontab.Job

	if slices.Contains(unitfile.Enabled(c.root), crontab.Target) {
		jobs = slices.DeleteFunc(jobs, func(job crontab.Job) bool {
			reads := job.Common && (job.Table == crontab.Main ||
				slices.Contains([]string{crontab.Dir, crontab.Users}, path.Dir(job.Table)))
			if reads {
				kept = append(kept, job)
			}

			return reads
		})
	}

	_, mails := unitfile.Find(c.root, strings.Replace(mailer, "@", "@job", 1))
	todo := &plan{
		timers: timers(c.root, jobs), kept: kept, links: c.links(), mails: mails, running: c.running(), blockers: nil,
		notes: nil,
	}

	todo.blockers = c.blockers(todo, problems)
	todo.notes = c.notes(todo, skipped)

	return todo, nil
}

// blockers are what keeps the conversion from starting.
func (c *conversion) blockers(todo *plan, problems []crontab.Problem) []migration.Remark {
	var inputs, busy []string

	unread := make([]string, 0, len(problems))
	for _, item := range problems {
		unread = append(unread, item.Where+": "+item.Text)
	}

	for _, item := range todo.timers {
		if item.hidden && item.Input != "" {
			inputs = append(inputs, item.Where())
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
			mailed = append(mailed, item.name+timerSuffix)
		}

		if item.Schedule.Every >= day {
			long = append(long, item.name+timerSuffix)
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
	return slices.DeleteFunc(unitfile.Enabled(c.root), func(name string) bool {
		return !strings.HasPrefix(unitfile.Text(c.root, path.Join(initsys.Units, name)), written) ||
			slices.ContainsFunc(todo.timers, func(item timer) bool { return item.name+timerSuffix == name })
	})
}

// links are the links that start the cron with systemd.
func (c *conversion) links() []string {
	entries, err := c.root.ReadDir(initsys.Units)
	if err != nil {
		return nil
	}

	var found []string

	for _, entry := range entries {
		link := path.Join(initsys.Units, entry.Name(), c.cron+unitfile.ServiceSuffix)

		_, err := c.root.Lstat(link)
		if err == nil && initsys.StartsUnits(entry.Name()) {
			found = append(found, link)
		}
	}

	return found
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

	for _, item := range todo.timers {
		err = c.writeUnits(&item, todo.mails)
		if err != nil {
			return fmt.Errorf("write %s: %w", item.name+timerSuffix, err)
		}
	}

	return nil
}

func (c *conversion) writeUnits(item *timer, mails bool) error {
	secrets := item.file(envSuffix)

	// The one of an earlier run would keep what the job no longer has.
	err := os.Remove(c.root.Host(secrets))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}

	if err == nil && item.hidden {
		err = migration.WriteFile(c.root, secrets, item.secrets(), item.Table)
	}

	if err == nil {
		err = migration.WriteFile(c.root, item.file(unitfile.ServiceSuffix), item.service(mails), "")
	}

	if err == nil {
		err = migration.WriteFile(c.root, item.file(timerSuffix), item.timer(), "")
	}

	if err != nil {
		return err
	}

	return migration.Relink(c.root, path.Join(timersWants, item.name+timerSuffix), item.file(timerSuffix))
}

// start has systemd read the units, start the timers and stop the cron, in this order: a job may run twice if its time
// comes in between, and never be lost. A timer for the start of the system would run its job now, so it waits for the
// next one.
func (c *conversion) start(ctx context.Context, todo *plan) error {
	names := []string{"restart"}

	for _, item := range todo.timers {
		if !item.Schedule.Boot {
			names = append(names, item.name+timerSuffix)
		}
	}

	steps := [][]string{{"daemon-reload"}}
	if len(names) > 1 {
		steps = append(steps, names)
	}

	if len(todo.running) > 0 {
		steps = append(steps, []string{"stop", c.cron + unitfile.ServiceSuffix})
	}

	for _, args := range steps {
		cmd, err := cli.Program(ctx, c.opts.systemctl, args...)
		if err != nil {
			return err
		}

		cmd.Stdout, cmd.Stderr = c.stderr, c.stderr

		err = cmd.Run()
		if err != nil {
			return fmt.Errorf("systemctl %s: %w; look at it and run %s again", args[0], err, command)
		}
	}

	return nil
}

// disable keeps systemd from starting the cron.
func (c *conversion) disable(todo *plan) error {
	for _, link := range todo.links {
		err := os.Remove(c.root.Host(link))
		if err != nil {
			return fmt.Errorf("disable %s: %w", c.cron, err)
		}
	}

	return nil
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
