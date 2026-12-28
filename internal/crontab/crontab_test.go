package crontab_test

import (
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	fcronSpool = "/var/spool/fcron/"
	rootTable  = fcronSpool + "root.orig"
	command    = "/bin/true"
	everyDay   = "*-*-* "
	bothDays   = "0 3 1 * mon"
	eitherDay  = "Mon *-*-* 03:00:00 | *-*-01 03:00:00"
	always     = "* * * * *"
	nightly    = "10 2 * * *"
	frequently = "*/10 * * * *"
	noCalendar = "is no calendar that glus can follow"
	noCommand  = "has no command"
	noSchedule = "is no schedule with a command, nor sets a variable"
)

// read reads the tables of the cron called name in a system with files, by their path.
func read(t *testing.T, name string, files map[string]string) ([]crontab.Job, []crontab.Problem) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/passwd", "root:x:0:0::/root:/bin/sh\nweb:x:80:80::/srv:/bin/false\n")

	for file, content := range files {
		vdbtest.File(t, dir, file, content)
	}

	jobs, problems, err := crontab.Read(vdbtest.Root(t, dir), name)
	if err != nil {
		t.Fatal(err)
	}

	return jobs, problems
}

// one is the only job of the line, in the system table of the cron called name.
func one(t *testing.T, name, line string) crontab.Job {
	t.Helper()

	jobs, problems := read(t, name, map[string]string{crontab.Main: line + "\n", rootTable: line + "\n"})
	if len(jobs) != 1 || len(problems) != 0 {
		t.Fatalf("Read(%s) of %q = %+v, problems %+v", name, line, jobs, problems)
	}

	return jobs[0]
}

func TestTimesAsCalendars(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ cron, times, want string }{
		{crontab.Cronie, nightly, everyDay + "02:10:00"},
		{crontab.Cronie, always, everyDay + "*:*:00"},
		{crontab.Cronie, frequently, everyDay + "*:00/10:00"},
		{crontab.Cronie, "5-55/10 8-18 * * 1-5", "Mon..Fri " + everyDay + "08..18:05/10:00"},
		{crontab.Cronie, "*/9223372036854775807 0 * * *", everyDay + "00:00:00"},
		{crontab.Cronie, "1,15 */12 * * *", everyDay + "00,12:01,15:00"},
		{crontab.Cronie, "0 0 * * 0", "Sun " + everyDay + "00:00:00"},
		{crontab.Cronie, "0 0 * * 6,7", "Sat,Sun " + everyDay + "00:00:00"},
		{crontab.Cronie, "0 0 1 JAN,jul *", "*-01,07-01 00:00:00"},
		{crontab.Cronie, "@weekly", "Sun " + everyDay + "00:00:00"},
		{crontab.Cronie, "@yearly", "*-01-01 00:00:00"},
		// Both days: any of them for the crons that come from that of Vixie, unless one begins with "*".
		{crontab.Cronie, bothDays, eitherDay},
		{crontab.Vixie, bothDays, eitherDay},
		{crontab.Cronie, "0 3 1-31 * mon", everyDay + "03:00:00"},
		{crontab.Cronie, "0 3 */2 * mon", "Mon *-*-01/2 03:00:00"},
		{crontab.SystemdCron, bothDays, "Mon *-*-01 03:00:00"},
		{crontab.Fcron, "0 3 1-7 * mon", "Mon *-*-01..07 03:00:00"},
		{crontab.Fcron, "&dayor " + bothDays, eitherDay},
		{crontab.Fcron, "0 22-3 * * *", everyDay + "00..03,22,23:00:00"},
		{crontab.Fcron, "0 21-3/2 * * *", everyDay + "01,03,21,23:00:00"},
		{crontab.Fcron, "0 0 * * 1-5~3", "Mon,Tue,Thu,Fri " + everyDay + "00:00:00"},
		{crontab.Fcron, "0 0 * * *~7", "Mon..Sat " + everyDay + "00:00:00"},
		// fcron and dcron count the days of the month from 0.
		{crontab.Fcron, "0 0 */2 * *", "*-*-02/2 00:00:00"},
	} {
		line := test.times + " root " + command

		got := one(t, test.cron, line)
		if text := strings.Join(got.Schedule.Times.Calendars(), " | "); text != test.want || got.Command != command {
			t.Errorf("%s: %q = %q, command %q; want %q", test.cron, test.times, text, got.Command, test.want)
		}
	}
}

func TestLinesThatCannotBeFollowed(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ cron, line, want string }{
		{crontab.Cronie, "60 * * * * root x", "the minute 60 is out of range"},
		{crontab.Cronie, "0 22-3 * * * root x", "the hour 22-3 is out of range"},
		{crontab.Cronie, "0 0 0 * * root x", "the day of the month 0 is out of range"},
		{crontab.Cronie, "0~30 * * * * root x", "the minute 0~30 cannot be read as a list of numbers, ranges and steps"},
		{crontab.Cronie, "5/10 * * * * root x", "the minute 5/10 cannot be read as a list of numbers, ranges and steps"},
		{crontab.Cronie, "*/0 * * * * root x", "the minute */0 cannot be read as a list of numbers, ranges and steps"},
		{crontab.Cronie, "* * * * * root", noCommand},
		{crontab.Cronie, "* * * * * root %input", noCommand},
		{crontab.Cronie, "* * *", noSchedule},
		{crontab.Cronie, "- 0 0 0 0", noSchedule},
		{crontab.Cronie, "@often root x", noSchedule},
		{crontab.Cronie, "!mail(false)", noSchedule},
		{crontab.Fcron, "0 0 0 * * x", "the day of the month 0 is out of range"},
		{crontab.Fcron, "%daily * 3-5 x", "runs once in each period of %, which has no equivalent: give it its times"},
		{crontab.Fcron, "&3 0 * * * * x", "runs only some of its times"},
		{crontab.Fcron, "&runfreq(2) 0 * * * * x", "runfreq(2) runs only some of its times"},
		{crontab.Fcron, "&runonce 0 * * * * x", "runonce runs once, and not again until the system starts"},
		{crontab.Fcron, "&often 0 * * * * x", "often is no option of fcron"},
		{crontab.Fcron, "&mail(maybe) 0 * * * * x", "mail(maybe) has a wrong value"},
		{crontab.Fcron, "&nice(40) 0 * * * * x", "nice(40) has a wrong value"},
		{crontab.Fcron, "&mail(false 0 * * * * x", "mail(false cannot be read as options of fcron"},
		{crontab.Fcron, "!tzdiff(2)", "tzdiff(2) shifts the hours: use timezone"},
		{crontab.Fcron, "@ often x", "has no time between two runs, as 30, 2h or 1d"},
		{crontab.Fcron, "@resume x", "runs when the system resumes"},
		{crontab.Fcron, "@ 10", noCommand},
		{crontab.Fcron, "@ 60000m x", "has no time between two runs, as 30, 2h or 1d"},
		{crontab.Fcron, "&jitter(300) 0 * * * * x", "jitter(300) has a wrong value"},
		{crontab.Fcron, "nothing", noSchedule},
	} {
		jobs, problems := read(t, test.cron, map[string]string{crontab.Main: test.line, rootTable: "\n" + test.line})
		if len(jobs) != 0 || len(problems) != 1 || problems[0].Text != test.want {
			t.Errorf("%s: %q = %+v, problems %+v; want %q", test.cron, test.line, jobs, problems, test.want)
		}
	}
}

// describe words what a job is, but for its variables CRON_TZ and RANDOM_DELAY, which are its zone and its delay.
func describe(job *crontab.Job) string {
	parts := []string{job.Where(), job.User, "[" + job.Command + "]"}

	switch schedule := job.Schedule; {
	case schedule.Boot:
		parts = append(parts, "at the start")
	case schedule.Times == nil:
		parts = append(parts, "every "+schedule.Every.String()+" after "+schedule.First.String())
	default:
		parts = append(parts, strings.Join(schedule.Times.Calendars(), " | "))
	}

	for _, option := range []struct {
		text string
		set  bool
	}{
		{"zone " + job.Schedule.Zone, job.Schedule.Zone != ""},
		{"input " + strconv.Quote(job.Input), job.Input != ""},
		{"delay " + job.Delay.String(), job.Delay != 0},
		{"nice " + strconv.Itoa(job.Nice), job.Nice != 0},
		{"mail failures", job.Mail == crontab.MailFailure},
		{"mail nothing", job.Mail == crontab.MailNever},
		{"catch up", job.CatchUp},
		{"private", job.Private != ""},
		{"lost " + strings.Join(job.Lost, " "), len(job.Lost) > 0},
	} {
		if option.set {
			parts = append(parts, option.text)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(job.Variables)) {
		if name != "CRON_TZ" && name != "RANDOM_DELAY" {
			parts = append(parts, name+"="+job.Variables[name])
		}
	}

	return strings.Join(parts, ", ")
}

// check compares the jobs of the cron called name in a system with files to want.
func check(t *testing.T, name string, files map[string]string, want ...string) []crontab.Problem {
	t.Helper()

	jobs, problems := read(t, name, files)

	got := make([]string, 0, len(jobs))
	for index := range jobs {
		got = append(got, describe(&jobs[index]))
	}

	if !slices.Equal(got, want) {
		t.Errorf("Read(%s) =\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	return problems
}

func TestTablesOfCronie(t *testing.T) {
	t.Parallel()

	problems := check(t, crontab.Cronie, map[string]string{
		crontab.Main: "# The system\nMAILTO=\"\"\nPATH = '/bin:/sbin'\n\n-10 2 * * *  web  /bin/a  b \n",
		crontab.Dir + "/office": "RANDOM_DELAY=30\nCRON_TZ=Europe/Madrid\n@daily root -n date +\\%F%one%two\n" +
			"MAILTO=boss\n@reboot root " + command + "\n",
		crontab.Dir + "/wrong":      "RANDOM_DELAY=some\n* * * * * root /bin/late\n",
		crontab.Dir + "/office~":    "* * * * * root /bin/backup\n",
		crontab.Dir + "/.hidden":    "* * * * * root /bin/hidden\n",
		crontab.Users + "/web":      "0 1 * * * /srv/run\n",
		crontab.Users + "/tmp.XXXX": "0 1 * * * /srv/edited\n",
	},
		"/etc/crontab:5, web, [/bin/a  b], *-*-* 02:10:00, mail nothing, private, MAILTO=, PATH=/bin:/sbin",
		"/etc/cron.d/office:3, root, [date +%F], *-*-* 00:00:00, zone Europe/Madrid, input \"one\\ntwo\\n\", "+
			"delay 30m0s, mail failures, private",
		"/etc/cron.d/office:5, root, [/bin/true], at the start, zone Europe/Madrid, private, MAILTO=boss",
		"/var/spool/cron/crontabs/web:1, web, [/srv/run], *-*-* 01:00:00, private",
	)

	want := []crontab.Problem{{Where: "/etc/cron.d/wrong:2", Text: "RANDOM_DELAY is no number of minutes: some"}}
	if !slices.Equal(problems, want) {
		t.Errorf("the problems of cronie = %+v; want %+v", problems, want)
	}
}

func TestTablesOfDebian(t *testing.T) {
	t.Parallel()

	check(t, crontab.Vixie, map[string]string{
		crontab.Main:                 "0 1 * * * root /bin/main\n",
		crontab.Dir + "/package":     "0 2 * * * root /bin/package\n",
		crontab.Dir + "/package.old": "0 3 * * * root /bin/old\n",
	},
		"/etc/crontab:1, root, [/bin/main], *-*-* 01:00:00, private",
		"/etc/cron.d/package:1, root, [/bin/package], *-*-* 02:00:00, private",
	)
}

func TestTablesOfDcron(t *testing.T) {
	t.Parallel()

	problems := check(t, crontab.Dcron, map[string]string{
		crontab.Main:                 "0 1 * * * root /bin/main\n",
		crontab.Dir + "/cron.update": "package\n",
		crontab.Dir + "/package": "0 2 * * * ID=night 50% off\n@weekly ID=week /bin/week\n" +
			"0 2 1 * 1 /bin/second\n0 2 * * * AFTER=night /bin/after\nPATH=/bin\nA='b c d e f'\n",
	},
		"/etc/cron.d/package:1, root, [50% off], *-*-* 02:00:00, private",
		"/etc/cron.d/package:2, root, [/bin/week], Sun *-*-* 00:00:00, catch up, private",
	)

	want := []crontab.Problem{
		{
			Where: "/etc/cron.d/package:3",
			Text:  "dcron takes both days as a week of the month, as in the second Monday",
		},
		{Where: "/etc/cron.d/package:4", Text: "sets AFTER= or FREQ=, which only dcron has"},
		{Where: "/etc/cron.d/package:5", Text: "sets a variable, which dcron does not take"},
		{Where: "/etc/cron.d/package:6", Text: "sets a variable, which dcron does not take"},
	}
	if !slices.Equal(problems, want) {
		t.Errorf("the problems of dcron = %+v; want %+v", problems, want)
	}
}

func TestTablesOfFcron(t *testing.T) {
	t.Parallel()

	problems := check(
		t,
		crontab.Fcron,
		map[string]string{
			"/etc/fcron/fcron.conf": "# settings\nshell = /bin/bash\nfcrontabs = /var/spool/other\n",
			"/var/spool/other/root.orig": "!serial(true),erroronlymail\nMAILTO=boss\nUSER=nobody\n" +
				"&bootrun,jitter(60),nice(5),timezone(UTC) 0 4 * * * web /bin/a \\\n  b\n" +
				"@first(5),mail(false) 1d2h /bin/c\n@ 30 rooted /bin/d\n" +
				"@mail(false),nolog(true) 10 /usr/libexec/check_system_crontabs -s 0\n" +
				"&reset,dayand,lavg(1,2,3),mailto(web),runas(web) 0 5 * * * /bin/e\n",
			"/var/spool/other/web.orig":    "@10 1h30 root /bin/f\n@reboot /bin/up\n",
			"/var/spool/other/root":        "compiled",
			"/var/spool/other/systab.orig": "# WARNING!!!  DO NOT EDIT THIS FILE!!! #\n0 0 * * * /bin/stale\n",
			// The tables of the system are a single one, whose settings go from one to the next.
			crontab.Main:                 "!mail(false)\n0 1 * * * root /bin/g\n",
			crontab.Dir + "/package":     "HOME=/srv\n@daily /bin/h\n",
			"/etc/fcron/fcrontab":        "0 0 * * * /bin/i\n",
			crontab.Users + "/unrelated": "0 0 * * * /bin/none\n",
		},
		"/var/spool/other/root.orig:4, web, [/bin/a   b], *-*-* 04:00:00, zone UTC, delay 1m0s, nice 5, mail failures, "+
			"catch up, private, lost serial, MAILTO=boss, SHELL=/bin/bash",
		"/var/spool/other/root.orig:6, root, [/bin/c], every 26h0m0s after 5m0s, mail nothing, private, "+
			"lost serial, MAILTO=boss, SHELL=/bin/bash",
		"/var/spool/other/root.orig:7, root, [rooted /bin/d], every 30m0s after 30m0s, mail failures, private, "+
			"lost serial, MAILTO=boss, SHELL=/bin/bash",
		"/var/spool/other/root.orig:9, web, [/bin/e], *-*-* 05:00:00, private, lost lavg, MAILTO=web, "+
			"SHELL=/bin/bash",
		"/etc/crontab:2, root, [/bin/g], *-*-* 01:00:00, mail nothing, private, HOME=/srv, SHELL=/bin/bash",
		"/etc/cron.d/package:2, root, [/bin/h], *-*-* 00:00:00, mail nothing, private, HOME=/srv, SHELL=/bin/bash",
		"/etc/fcron/fcrontab:1, root, [/bin/i], *-*-* 00:00:00, mail nothing, private, HOME=/srv, SHELL=/bin/bash",
		// Only root runs jobs as others.
		"/var/spool/other/web.orig:1, web, [/bin/f], every 1h30m0s after 10m0s, private, SHELL=/bin/bash",
		"/var/spool/other/web.orig:2, web, [/bin/up], at the start, private, SHELL=/bin/bash",
	)
	if len(problems) != 0 {
		t.Errorf("the problems of fcron = %+v", problems)
	}
}

func TestTableOfTheSystemWithoutSystab(t *testing.T) {
	t.Parallel()

	jobs, _ := read(t, crontab.Fcron, map[string]string{crontab.Main: "* * * * * root /bin/unread\n"})
	if len(jobs) != 0 {
		t.Errorf("fcron runs the tables of the system only when it has systab: %+v", jobs)
	}
}

func TestATableThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/passwd", "web:x:80:80::/srv:/bin/false\n")
	vdbtest.File(t, dir, crontab.Users+"/web", "")
	root := vdbtest.Root(t, dir)

	err := os.Chmod(root.Host(crontab.Users+"/web"), 0)
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = crontab.Read(root, crontab.Cronie)
	if err == nil {
		t.Error("Read() of a table without permission = nil")
	}
}

func TestInstalledTellsWhatTheInitStarts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	for _, name := range []string{crontab.Fcron, crontab.Cronie} {
		vdbtest.File(t, dir, "/usr/lib/systemd/system/"+name+".service", "")
		vdbtest.File(t, dir, initsys.Scripts+"/"+name, "")
	}

	vdbtest.File(t, dir, "/usr/lib/systemd/system/"+crontab.Target, "")
	vdbtest.Link(t, dir, initsys.Runlevels+"/default/"+crontab.Cronie, initsys.Scripts+"/"+crontab.Cronie)
	vdbtest.Link(
		t,
		dir,
		initsys.Units+"/multi-user.target.wants/"+crontab.Target,
		"/usr/lib/systemd/system/cron.target",
	)

	idle := func(name string) crontab.Cron { return crontab.Cron{Name: name, Starts: false} }
	starts := func(name string) crontab.Cron { return crontab.Cron{Name: name, Starts: true} }

	got := crontab.Installed(vdbtest.Root(t, dir))
	want := []crontab.Cron{starts(crontab.Cronie), idle(crontab.Fcron), idle(crontab.SystemdCron)}

	if !slices.Equal(got, want) {
		t.Errorf("Installed() with OpenRC = %+v; want %+v", got, want)
	}

	vdbtest.Dir(t, dir, initsys.SystemdBooted)

	got = crontab.Installed(vdbtest.Root(t, dir))
	want = []crontab.Cron{starts(crontab.SystemdCron), idle(crontab.Fcron), idle(crontab.Cronie)}

	if !slices.Equal(got, want) {
		t.Errorf("Installed() with systemd = %+v; want %+v", got, want)
	}
}

// TestBackslashes reads those of the command as the cron does.
func TestBackslashes(t *testing.T) {
	t.Parallel()

	const pair = `sed s/a\\b//`

	for _, test := range []struct{ cron, line, command, input string }{
		{crontab.Vixie, pair, `sed s/a\b//`, ""},
		{crontab.Cronie, pair, pair, ""},
		{crontab.Vixie, `cat a\%b`, `cat a%b`, ""},
		{crontab.Vixie, `cat a\\%b`, `cat a\`, "b\n"},
		{crontab.Cronie, `cat a\\%b`, `cat a\\`, "b\n"},
		{crontab.Cronie, `cat a%b\\%c`, `cat a`, "b\\%c\n"},
	} {
		got := one(t, test.cron, nightly+" root "+test.line)
		if got.Command != test.command || got.Input != test.input {
			t.Errorf("%s: %s = %q, input %q; want %q, %q",
				test.cron, test.line, got.Command, got.Input, test.command, test.input)
		}
	}
}
