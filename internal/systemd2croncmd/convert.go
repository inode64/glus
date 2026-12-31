package systemd2croncmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/lostfiles"
)

// conversion is a run of glus systemd2cron.
type conversion struct {
	root           *fsroot.Root
	opts           *options
	stdout, stderr io.Writer
	cron           crontab.Cron
}

// plan is what the conversion does, and what is in its way.
type plan struct {
	// texts are the tables to write, by their file, and tasks their jobs.
	texts map[string]string
	tasks []*task
	// ready are the timers whose job is in the tables of the cron already.
	ready []string
	// links have the cron start with the system.
	links           []unitfile.Link
	blockers, notes []migration.Remark
}

func (c *conversion) run(ctx context.Context) int {
	todo, err := c.plan()
	if err != nil {
		return cli.Fail(c.stderr, command, err, cli.ExitIncomplete)
	}

	status, goesOn := migration.Plan{
		Text: c.words(todo), Blockers: todo.blockers, Empty: len(todo.timers()) == 0, Pretend: c.opts.pretend,
	}.Tell(c.stdout)
	if !goesOn {
		return status
	}

	err = c.write(todo)
	if err == nil && initsys.Systemd(c.root) {
		err = c.start(ctx, todo)
	}

	if err == nil {
		err = c.disable(todo)
	}

	if err != nil {
		return cli.Fail(c.stderr, command, err, migration.ExitBlocked)
	}

	return cli.Write(c.stdout, c.ending(todo), cli.ExitOK)
}

// timers are those that the conversion disables.
func (p *plan) timers() []string {
	names := slices.Clone(p.ready)
	for _, item := range p.tasks {
		names = append(names, item.timer)
	}

	return names
}

// plan reads the timers and tells what the conversion does.
func (c *conversion) plan() (*plan, error) {
	units, unknown, packaged := c.units()

	jobs, _, err := crontab.Read(c.root, c.cron.Name)
	if err != nil {
		return nil, fmt.Errorf("read the tables of %s: %w", c.cron.Name, err)
	}

	todo := &plan{texts: map[string]string{}, tasks: nil, ready: nil, links: c.links(), blockers: nil, notes: nil}
	writer := tableOf(c.cron.Name)
	jobs = c.withoutOwn(jobs, units, writer)

	var problems, foreign []string

	for _, unit := range units {
		item := read(c.root, unit)

		c.packaged(item)

		item.file = path.Join(crontab.Dir, writer.name(item.timer))

		jobs = item.takeJobs(jobs)
		if len(item.schedules) == 0 && len(item.problems) == 0 {
			todo.ready = append(todo.ready, item.timer)

			continue
		}

		item.problems = append(item.problems, item.fileErrors...)
		slices.Sort(item.problems)

		text := ""
		if len(item.problems) == 0 {
			text, err = writer.text(item)
			if err != nil {
				item.refuse(err.Error())
			}
		}

		for _, problem := range item.problems {
			problems = append(problems, item.timer+": "+problem)
		}

		if _, taken := todo.texts[item.file]; taken || c.foreign(item.file, item.timer) {
			foreign = append(foreign, item.file+", for "+item.timer)
		}

		todo.texts[item.file] = text
		todo.tasks = append(todo.tasks, item)
	}

	todo.blockers = c.blockers(todo, unknown, problems, foreign)
	todo.notes = c.notes(todo, writer, jobs, packaged)

	return todo, nil
}

// Exclude every table that this conversion may rewrite before matching the first timer.
func (c *conversion) withoutOwn(jobs []crontab.Job, units []unitfile.Unit, writer *table) []crontab.Job {
	own := make(map[string]bool, len(units))
	for _, unit := range units {
		file := path.Join(crontab.Dir, writer.name(unit.Name))
		if !c.foreign(file, unit.Name) {
			own[file] = true
		}
	}

	return slices.DeleteFunc(jobs, func(job crontab.Job) bool { return own[job.Table] })
}

func (t *task) refuse(text string) { t.problems = append(t.problems, text) }

// takeJobs leaves the schedules that still need a line and the jobs available to other timers.
// Several copies of one line cannot account for another time of the same timer.
func (t *task) takeJobs(jobs []crontab.Job) []crontab.Job {
	if len(t.problems) != 0 {
		return jobs
	}

	missing := t.schedules[:0]

	for _, schedule := range t.schedules {
		before := len(jobs)
		jobs = slices.DeleteFunc(jobs, func(job crontab.Job) bool {
			return job.User == t.user && (job.Command == t.script || job.Command == t.command) &&
				job.Delay == t.delay && schedule.Equal(job.Schedule)
		})

		if len(jobs) == before {
			missing = append(missing, schedule)
		}
	}

	t.schedules = missing

	return jobs
}

// units are the timers to convert, the names of those that the system does not have, and the enabled ones of packages,
// which stay with systemd unless they are named.
func (c *conversion) units() ([]unitfile.Unit, []string, []string) {
	var (
		units             []unitfile.Unit
		unknown, packaged []string
	)

	seen := map[string]bool{}
	for name := range c.opts.skip {
		seen[name] = true
		if unit, found := unitfile.Find(c.root, name); found {
			seen[unit.Name] = true
		}
	}

	for _, name := range c.opts.timers {
		unit, found := unitfile.Find(c.root, name)

		switch {
		case seen[name] || seen[unit.Name]:
		case !found:
			unknown = append(unknown, name)
		default:
			seen[unit.Name] = true
			units = append(units, unit)
		}
	}

	for _, name := range unitfile.Enabled(c.root) {
		unit, found := unitfile.Find(c.root, name)

		switch {
		case !found || path.Ext(name) != unitfile.TimerSuffix || seen[unit.Name]:
		case len(c.opts.timers) == 0 && path.Dir(unit.File) == initsys.Units:
			seen[unit.Name] = true
			units = append(units, unit)
		default:
			packaged = append(packaged, name)
		}
	}

	return units, unknown, packaged
}

// packaged refuses the timer when a link of a package starts it, which glus does not remove.
func (c *conversion) packaged(item *task) {
	for _, dir := range lostfiles.UnitDirs() {
		if links := unitfile.Links(c.root, dir, item.timer); dir != initsys.Units && len(links) > 0 {
			item.refuse("is started by " + links[0] + ", which a link of that name to " + unitfile.Masked + " in " +
				path.Join(initsys.Units, path.Base(path.Dir(links[0]))) + " hides")

			return
		}
	}
}

// foreign tells whether the table is there and glus did not write it for the timer.
func (c *conversion) foreign(file, timer string) bool {
	content, err := c.root.ReadFileLimit(file, unitfile.Limit)

	return !errors.Is(err, fs.ErrNotExist) && !strings.HasPrefix(string(content), heading(timer)+"\n")
}

// links are those that have the cron start with the system, when it does not yet.
func (c *conversion) links() []unitfile.Link {
	runlevels, err := c.root.Stat(initsys.Runlevels + "/default")

	switch {
	case c.cron.Starts:
		return nil
	case err == nil && runlevels.IsDir() && !initsys.Systemd(c.root):
		return []unitfile.Link{{
			Name:   path.Join(initsys.Runlevels, "default", c.cron.Name),
			Target: path.Join(initsys.Scripts, c.cron.Name),
		}}
	}

	unit, found := unitfile.Find(c.root, c.cron.Service())
	if !found {
		return nil
	}

	return unitfile.Missing(c.root, unitfile.Enabling(c.root, unit, map[string]bool{}))
}

// blockers are what keeps the conversion from starting.
func (c *conversion) blockers(todo *plan, unknown, problems, foreign []string) []migration.Remark {
	var unread, still []string

	if c.cron.Name == crontab.Fcron && len(todo.tasks) > 0 {
		name, there := crontab.Systab(c.root)
		if !there {
			unread = append(unread, name)
		}
	}

	if !c.cron.Starts && len(todo.links) == 0 {
		still = append(still, c.cron.Service())
	}

	return migration.Remarks(
		migration.Remark{Text: "Timers that the system does not have", Items: unknown},
		migration.Remark{
			Text:  "Timers that " + c.cron.Name + " cannot do the same as: change them, or leave them to systemd with --skip",
			Items: problems,
		},
		migration.Remark{
			Text:  "Tables that glus did not write for these timers: remove them, or use --skip",
			Items: foreign,
		},
		migration.Remark{
			Text: "fcron only reads /etc/cron.d when check_system_crontabs makes a table of it, which is not there: " +
				"run it, from the table of root too",
			Items: unread,
		},
		migration.Remark{Text: "A cron without a unit that starts it", Items: still},
	)
}

// overlapping are the timers whose jobs the cron starts again while they run.
func (c *conversion) overlapping(todo *plan) []string {
	if c.cron.Name != crontab.Cronie && c.cron.Name != crontab.Vixie {
		return nil
	}

	return todo.timers()
}

// notes tell what differs between the timers and their jobs. others are the jobs in the tables of the cron that
// no timer of the conversion has.
func (c *conversion) notes(
	todo *plan, writer *table, others []crontab.Job, packaged []string,
) []migration.Remark {
	var lost, missed, mailed, clock, begun []string

	for _, item := range todo.tasks {
		if len(item.lost) > 0 {
			lost = append(lost, item.timer+": "+strings.Join(item.lost, ", "))
		}

		if item.catchUp && !writer.catchesUp() {
			missed = append(missed, item.timer)
		}

		if item.mail == crontab.MailFailure && !writer.mailsFailures() {
			mailed = append(mailed, item.timer)
		}

		if c.cron.Name != crontab.Fcron &&
			slices.ContainsFunc(item.schedules, func(when crontab.Schedule) bool { return when.Every > 0 }) {
			clock = append(clock, item.timer)
		}
	}

	if !c.cron.Starts {
		for index := range others {
			begun = append(begun, others[index].Where())
		}
	}

	return migration.Remarks(
		migration.Remark{
			Text: "Settings that " + c.cron.Name + " does not have, and are lost", Items: lost,
		},
		migration.Remark{
			Text:  "Timers that ran a job later when the system was off at its time, and " + c.cron.Name + " does not",
			Items: missed,
		},
		migration.Remark{
			Text:  "Jobs whose output " + c.cron.Name + " mails even when they end well",
			Items: mailed,
		},
		migration.Remark{
			Text:  "Jobs that " + c.cron.Name + " starts again while the last run goes on, and systemd does not",
			Items: c.overlapping(todo),
		},
		migration.Remark{
			Text:  "Timers that counted the time since the last run, and now run at the times of a clock",
			Items: clock,
		},
		migration.Remark{
			Text:  "Other jobs in the tables of " + c.cron.Name + ", which it runs from now on",
			Items: begun,
		},
		migration.Remark{
			Text: "Enabled timers that stay with systemd: name them to convert them", Items: packaged,
		},
	)
}

// words tell the plan.
func (c *conversion) words(todo *plan) string {
	lines := []string{"Cron: " + c.cron.Name}

	writes := slices.DeleteFunc(slices.Clone(todo.tasks), func(item *task) bool { return todo.texts[item.file] == "" })
	if len(writes) > 0 {
		lines = append(lines, "Tables to write in "+crontab.Dir+":")
	}

	for _, item := range writes {
		lines = append(
			lines,
			"  "+cli.Quote(path.Base(item.file)+", for "+item.timer+": "+tableOf(c.cron.Name).words(item)),
		)
	}

	if len(todo.ready) > 0 {
		lines = append(lines, "Timers whose job is in the tables of "+c.cron.Name+" already:")
		for _, name := range todo.ready {
			lines = append(lines, "  "+cli.Quote(name))
		}
	}

	lines = append(lines, migration.Lines("In the way: ", todo.blockers)...)
	lines = append(lines, migration.Lines("Note: ", todo.notes)...)

	return strings.Join(lines, "\n") + "\n"
}

// write writes the tables, and the links that have the cron start.
func (c *conversion) write(todo *plan) error {
	if len(todo.texts) > 0 {
		err := migration.MakeDir(c.root, crontab.Dir)
		if err != nil {
			return err
		}
	}

	for _, item := range todo.tasks {
		err := migration.WriteFile(c.root, item.file, todo.texts[item.file], "")
		if err == nil && c.cron.Name == crontab.Dcron {
			err = c.tell(path.Base(item.file))
		}

		if err != nil {
			return fmt.Errorf("write %s: %w", item.file, err)
		}
	}

	err := migration.Enable(c.root, todo.links)
	if err != nil {
		return fmt.Errorf("enable %s: %w", c.cron.Name, err)
	}

	return nil
}

// tell has dcron read a table again, whose name it looks for in a file.
func (c *conversion) tell(name string) error {
	const mode = 0o600

	file, err := os.OpenFile(
		c.root.Host(path.Join(crontab.Dir, "cron.update")),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY,
		mode,
	)
	if err != nil {
		return fmt.Errorf("tell dcron: %w", err)
	}

	_, err = file.WriteString(name + "\n")

	return errors.Join(err, file.Close())
}

// start starts the cron and stops the timers, in this order: a job may run twice if its time comes in between, and
// never be lost.
func (c *conversion) start(ctx context.Context, todo *plan) error {
	err := migration.Systemctl(
		ctx,
		c.opts.systemctl,
		c.stderr,
		[]string{"daemon-reload"},
		[]string{"start", c.cron.Service()},
	)
	if err != nil {
		return err
	}

	if c.cron.Name == crontab.Fcron && len(todo.tasks) > 0 {
		cmd, err := cli.Program(ctx, c.opts.builder, "-i")
		if err != nil {
			return err
		}

		cmd.Stdout, cmd.Stderr = c.stderr, c.stderr

		err = cmd.Run()
		if err != nil {
			return fmt.Errorf("have fcron read %s: %w", crontab.Dir, err)
		}
	}

	return migration.Systemctl(ctx, c.opts.systemctl, c.stderr, append([]string{"stop"}, todo.timers()...))
}

// disable keeps systemd from starting the timers.
func (c *conversion) disable(todo *plan) error {
	for _, name := range todo.timers() {
		err := migration.Disable(c.root, name, unitfile.Links(c.root, initsys.Units, name))
		if err != nil {
			return err
		}
	}

	return nil
}

// ending tells who runs the jobs from now on.
func (c *conversion) ending(todo *plan) string {
	text := c.cron.Name + " runs " + cli.Plural(len(todo.timers()), "job", "jobs") + " of timers"

	if initsys.Systemd(c.root) || c.cron.Starts {
		return text + " now, and systemd does not start them\n"
	}

	return text + " once it starts: rc-service " + c.cron.Name + " start, or the next start of the system\n"
}
