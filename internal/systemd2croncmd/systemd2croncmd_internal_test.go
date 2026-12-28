package systemd2croncmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	unitsDir  = "/usr/lib/systemd/system/"
	unit      = initsys.Units + "/backup"
	link      = initsys.Units + "/timers.target.wants/"
	multiUser = initsys.Units + "/multi-user.target.wants/"
	backup    = crontab.Dir + "/backup"
	systab    = "/var/spool/fcron/systab.orig"
	none      = "none"
	nightly   = "OnCalendar=*-*-* 02:10:00"
	plain     = "ExecStart=/opt/backup.sh"
	head      = written + " from backup.timer\n"
	paths     = `PATH="` + servicePath + "\"\n"
	exports   = "export HOME=/root PATH=" + servicePath + "; "
	outOfWay  = "User=web"
)

// fixture is a system that systemd runs, with a cron that does not start and the timer backup.
type fixture struct {
	opts *options
	dir  string
	// called holds the arguments of the fake programs.
	called string
}

func newFixture(t *testing.T, cron, timer, service string) *fixture {
	t.Helper()

	dir := t.TempDir()
	called := filepath.Join(t.TempDir(), "called")
	fix := &fixture{
		dir: dir, called: called,
		opts: &options{
			skip: map[string]bool{}, timers: nil, cron: "", root: dir, pretend: false,
			systemctl: fakeprogram.Write(t, t.TempDir(), "systemctl", `echo "systemctl $@" >> `+called),
			builder:   fakeprogram.Write(t, t.TempDir(), "builder", `echo "builder $@" >> `+called),
		},
	}

	vdbtest.Dir(t, dir, initsys.SystemdBooted)
	vdbtest.File(t, dir, "/etc/passwd", "root:x:0:0::/root:/bin/sh\nweb:x:80:80::/srv/web:/bin/false\n")

	suffix := ".service"
	if cron == crontab.SystemdCron {
		cron, suffix = "cron", ".target"
	}

	vdbtest.File(t, dir, unitsDir+cron+suffix, "[Install]\nWantedBy=multi-user.target\n")
	vdbtest.File(t, dir, systab, "")
	fix.unit(t, "backup", timer, service)

	return fix
}

// unit writes and enables a timer with its service.
func (f *fixture) unit(t *testing.T, name, timer, service string) {
	t.Helper()

	file := initsys.Units + "/" + name
	vdbtest.File(t, f.dir, file+".timer", "[Timer]\n"+timer+"\n[Install]\nWantedBy=timers.target\n")
	vdbtest.File(t, f.dir, file+".service", "[Unit]\nDescription=A job\n[Service]\nType=oneshot\n"+service+"\n")
	vdbtest.Link(t, f.dir, link+name+".timer", file+".timer")
}

// convert runs the conversion and checks its exit status.
func (f *fixture) convert(t *testing.T, want int) string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), f.opts, &stdout, &stderr)
	if status != want {
		t.Fatalf("run() = %d, stdout\n%s\nstderr\n%s", status, stdout.String(), stderr.String())
	}

	return stdout.String() + stderr.String()
}

// text is the file called name, or none.
func (f *fixture) text(t *testing.T, name string) string {
	t.Helper()

	content, err := vdbtest.Root(t, f.dir).ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return none
	}

	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

// enabled tells whether the link is there.
func (f *fixture) enabled(name string) bool {
	_, err := os.Lstat(filepath.Join(f.dir, name))

	return err == nil
}

func contains(t *testing.T, got string, wants ...string) {
	t.Helper()

	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("run() lacks %q:\n%s", want, got)
		}
	}
}

// TestTableOfEachCron checks the table that glus writes for the same timer and each cron.
func TestTableOfEachCron(t *testing.T) {
	t.Parallel()

	const (
		timer   = nightly + "\nPersistent=true\nRandomizedDelaySec=2min\n"
		service = outOfWay + "\nNice=5\nWorkingDirectory=~\nEnvironment=MAILTO=boss \"NOTE=a b\"\n" +
			"ExecStart=/opt/backup.sh %% $$HOME \"x y\""
		// What a table without variables does in its command.
		steps = `export NOTE='a b' PATH=` + servicePath + "; "
		runs  = `/opt/backup.sh % '$HOME' 'x y'`
	)

	variables := "MAILTO=\"boss\"\nNOTE=\"a b\"\n" + paths
	escaped := strings.ReplaceAll(runs, "%", `\%`)

	for cron, want := range map[string]string{
		crontab.Fcron: "&reset,erroronlymail,mailto(boss),nice(5),bootrun,jitter(120) 10 2 * * * web " +
			"export HOME=/srv/web NOTE='a b' PATH=" + servicePath + "; cd /srv/web || exit; " + runs + "\n",
		crontab.Cronie: variables + "RANDOM_DELAY=\"2\"\n10 2 * * * web -n renice -n 5 -p $$ > /dev/null; " + escaped + "\n",
		crontab.Vixie: variables + `10 2 * * * web sleep "$(shuf -n 1 -i 0-120)"; renice -n 5 -p $$ > /dev/null; ` +
			escaped + "\n",
		crontab.Dcron: "10 2 * * * su -s /bin/sh -c " + cli.ShellWord(`sleep "$(shuf -n 1 -i 0-120)"; `+
			"renice -n 5 -p $$ > /dev/null; "+steps+runs) + " web\n",
		crontab.SystemdCron: variables + "RANDOM_DELAY=\"2\"\nPERSISTENT=\"yes\"\nCRON_MAIL_SUCCESS=\"never\"\n" +
			"10 2 * * * web renice -n 5 -p $$ > /dev/null; " + escaped + "\n",
	} {
		fix := newFixture(t, cron, timer, service)
		fix.convert(t, cli.ExitOK)

		file := backup
		if cron == crontab.SystemdCron {
			file += "-cron"
		}

		if got := fix.text(t, file); got != head+want {
			t.Errorf("the table of %s =\n%s\nwant\n%s", cron, got, head+want)
		}

		jobs, problems, err := crontab.Read(vdbtest.Root(t, fix.dir), cron)
		if err != nil || len(jobs) != 1 || len(problems) != 0 ||
			jobs[0].Schedule.Times.Calendars()[0] != "*-*-* 02:10:00" {
			t.Errorf("%s reads %+v, %+v, %v", cron, jobs, problems, err)
		}
	}
}

// timesTest is a timer for a cron, and what its table or the output of glus has.
type timesTest struct{ cron, timer, want string }

// checkTimes checks how the times of a timer begin a line of each cron, or why it cannot have them.
func checkTimes(t *testing.T, tests ...timesTest) {
	t.Helper()

	for _, test := range tests {
		fix := newFixture(t, test.cron, test.timer, plain)

		status := migration.ExitBlocked
		if strings.Contains(test.want, "root") || strings.Contains(test.want, "; ") {
			status = cli.ExitOK
		}

		got := fix.convert(t, status)

		if status == cli.ExitOK {
			got = fix.text(t, backup)
			if test.cron == crontab.SystemdCron {
				got = fix.text(t, backup+"-cron")
			}
		}

		if !strings.Contains(got, test.want) {
			t.Errorf("%s: %q =\n%s\nwant %q", test.cron, test.timer, got, test.want)
		}
	}
}

func TestDaysOfEachCron(t *testing.T) {
	t.Parallel()

	const (
		both   = "OnCalendar=Mon *-*-1..7 03:00"
		either = "OnCalendar=Mon 03:00\nOnCalendar=*-*-1 03:00"
		zone   = "OnCalendar=03:00 UTC"
		monday = `date +\%w | grep -q '[1]' || exit 0; `
	)

	checkTimes(
		t,
		timesTest{crontab.Fcron, both, "\n&reset,erroronlymail 0 3 1-7 * 1 root "},
		timesTest{crontab.Cronie, both, "\n0 3 1-7 * * root -n " + monday},
		timesTest{crontab.Vixie, both, "\n0 3 1-7 * * root " + monday},
		timesTest{crontab.Dcron, both, "\n0 3 1-7 * * date +%w | grep -q '[1]' || exit 0; "},
		timesTest{crontab.SystemdCron, both, "\n0 3 1-7 * 1 root "},
		timesTest{crontab.Fcron, either, "\n&reset,erroronlymail,dayor 0 3 1 * 1 root "},
		timesTest{crontab.Cronie, either, "\n0 3 1 * 1 root -n "},
		timesTest{crontab.Vixie, either, "\n0 3 1 * 1 root "},
		timesTest{
			crontab.Dcron,
			either,
			"dcron cannot run a job on some days of the month and also on some days of the week",
		},
		timesTest{crontab.SystemdCron, either, "systemd-cron cannot run a job on some days of the month"},
		timesTest{crontab.Fcron, zone, "\n&reset,erroronlymail,timezone(UTC) 0 3 * * * root "},
		timesTest{crontab.Cronie, zone, "\nCRON_TZ=\"UTC\"\n0 3 * * * root -n "},
		timesTest{crontab.Vixie, zone, "cron has no time zone for its jobs"},
		timesTest{crontab.Dcron, zone, "dcron has no time zone for its jobs"},
		timesTest{crontab.SystemdCron, zone, "\nCRON_TZ=\"UTC\"\nCRON_MAIL_SUCCESS=\"never\"\n0 3 * * * root "},
		timesTest{crontab.Cronie, both + " UTC", `root -n TZ=UTC date +\%w | grep`},
	)
}

func TestDistancesOfEachCron(t *testing.T) {
	t.Parallel()

	const (
		often = "OnBootSec=5min\nOnUnitActiveSec=2h"
		odd   = "OnUnitActiveSec=90min"
		boot  = "OnBootSec=3min"
		clock = "\n0 */2 * * * root "
		waits = "\n@reboot root sleep 180; "
	)

	checkTimes(
		t,
		timesTest{crontab.Fcron, often, "\n@reset,erroronlymail,first(300s) 120 root "},
		timesTest{crontab.Cronie, often, "\n0 */2 * * * root -n "},
		timesTest{crontab.Vixie, often, clock},
		timesTest{crontab.SystemdCron, often, clock},
		timesTest{crontab.Fcron, odd, "\n@reset,erroronlymail,first(5400s) 90 root "},
		timesTest{crontab.Vixie, odd, "cron cannot run a job so often"},
		timesTest{crontab.Fcron, "OnUnitActiveSec=30", "fcron cannot run a job more than once in a minute"},
		timesTest{crontab.Fcron, boot, waits},
		timesTest{crontab.Vixie, boot, waits},
		timesTest{crontab.Vixie, "OnBootSec=1min", "\n@reboot root cd /"},
		timesTest{crontab.Vixie, "OnCalendar=*:0/5:20", "\n*/5 * * * * root sleep 20; "},
		timesTest{
			crontab.Vixie,
			"OnCalendar=daily\nOnBootSec=10",
			"\n0 0 * * * root cd / || exit; /opt/backup.sh\n@reboot root ",
		},
		timesTest{crontab.Fcron, nightly + "\nRandomizedDelaySec=1h", `sleep "$(shuf -n 1 -i 0-3600)"; `},
		timesTest{crontab.Cronie, nightly + "\nRandomizedDelaySec=90", `sleep "$(shuf -n 1 -i 0-90)"; `},
	)
}

// TestCommandOfTheService checks the command that the cron of Debian gets for the settings of a service.
func TestCommandOfTheService(t *testing.T) {
	t.Parallel()

	const start = "cd / || exit; "

	for service, want := range map[string]string{
		plain:                              start + "/opt/backup.sh",
		"WorkingDirectory=/srv\n" + plain:  "cd /srv || exit; /opt/backup.sh",
		"WorkingDirectory=-/srv\n" + plain: "cd /srv; /opt/backup.sh",
		"WorkingDirectory=~\n" + plain:     "/opt/backup.sh",
		"WorkingDirectory=-/srv\nEnvironment=HOME=/srv\n" + plain:         "/opt/backup.sh",
		"WorkingDirectory=~\nEnvironment=HOME=/srv\n" + plain:             "cd /root || exit; /opt/backup.sh",
		`ExecStart=/bin/sh -c "a; b | c $$X"`:                             start + "a; b | c $X",
		`ExecStart=/bin/sh -c "a ${X}"`:                                   start + `/bin/sh -c "a ${X}"`,
		`ExecStart=/bin/bash -c "a; b"`:                                   start + "/bin/bash -c 'a; b'",
		"Environment=SHELL=/bin/bash\n" + `ExecStart=/bin/bash -c "a; b"`: start + "a; b",
		"ExecStart=/bin/a $X x${X}y \"q\\\"${X}$$\"":                      start + `/bin/a $X "x${X}y" "q\"${X}\$"`,
		"ExecStart=:/bin/a $X ${X}":                                       start + `/bin/a '$X' '${X}'`,
		"ExecStartPre=-/bin/a b\nExecStart=/bin/c ; /bin/d\nExecStartPost=+/bin/e": start +
			"{ /bin/a b || :; } && /bin/c && /bin/d && /bin/e",
		"ExecStart=/bin/a\nExecStart=\nExecStart=/bin/b %N %n %p-%i. %u %h %t": start +
			"/bin/b backup backup.service backup-. root /root /run",
		"IOSchedulingClass=idle\nUMask=077\n" + plain: "ionice -c 3 -p $$; umask 077; " + start + "/opt/backup.sh",
		"IOSchedulingClass=best-effort\nIOSchedulingPriority=7\n" + plain: "ionice -c 2 -n 7 -p $$; " + start +
			"/opt/backup.sh",
		"StandardOutput=append:/var/log/a b\n" + plain:         "exec >> '/var/log/a b' 2>&1; " + start + "/opt/backup.sh",
		"StandardOutput=null\nStandardError=file:/e\n" + plain: "exec > /dev/null 2> /e; " + start + "/opt/backup.sh",
		"StandardOutput=journal\n" + plain:                     start + "/opt/backup.sh",
		"User=web\nGroup=web\nStandardOutput=null\n" + plain:   "exec > /dev/null 2>&1; " + start + "/opt/backup.sh",
		"Environment=\"Q=it's\"\n" + plain:                     `export Q='it'\''s'; ` + start + "/opt/backup.sh",
		"EnvironmentFile=/etc/vars\nEnvironmentFile=-/etc/more\n" + plain: "set -a; . /etc/vars; set +a; " +
			"[ ! -e /etc/more ] || { set -a; . /etc/more; set +a; }; " + start + "/opt/backup.sh",
		plain + "\n[Unit]\nConditionPathExists=/a\nConditionPathExists=!/b": "[ -e /a ] || exit 0; [ ! -e /b ] || exit 0; " +
			start + "/opt/backup.sh",
	} {
		fix := newFixture(t, crontab.Vixie, nightly, service)
		vdbtest.File(t, fix.dir, "/etc/vars", "# Comment\n\nA=1\nB='x $y'\nC=\"a \\\"b\\\" \\$c\"\n")
		fix.convert(t, cli.ExitOK)

		text := fix.text(t, backup)
		_, got, _ := strings.Cut(text, "10 2 * * * ")
		_, got, _ = strings.Cut(got, " ")

		if got != want+"\n" {
			t.Errorf("%q =\n%s\nwant\n%s", service, got, want)
		}
	}
}

func TestWhatCronCannotDo(t *testing.T) {
	t.Parallel()

	for service, want := range map[string]string{
		"DynamicUser=yes\n" + plain:                       "DynamicUser= changes what the job does",
		"ExecStopPost=/bin/a\n" + plain:                   "ExecStopPost= changes what the job does",
		"StandardInput=data\n" + plain:                    "StandardInput=data gives an input to the job",
		"StandardOutput=socket\n" + plain:                 "StandardOutput=socket is no file",
		outOfWay + "\nStandardOutput=append:/a\n" + plain: "is a file that web may not write",
		"User=nobody\n" + plain:                           "runs as nobody, which is no name of a user of the system",
		"Group=www\n" + plain:                             "Group=www is not the group that cron gives to root",
		outOfWay + "\nNice=-5\n" + plain:                  "Nice=-5 is no priority that web may set",
		outOfWay + "\nExecStart=+/bin/a":                  "ExecStart=+ runs its program in a way that cron cannot",
		"ExecStart=@/bin/a b":                             "ExecStart=@ runs its program in a way that cron cannot",
		"ExecStart=/bin/a %m":                             "ExecStart=%m has a % that glus does not know",
		"ExecStart=/bin/a \"b":                            "has a quote without its end",
		`ExecStart=/bin/a "b\nc"`:                         "backup.service runs a command of several lines",
		"Environment=A=1":                                 "backup.service runs nothing",
		"EnvironmentFile=/etc/none\n" + plain:             "no such file or directory",
		"EnvironmentFile=/etc/vars\n" + plain:             "holds what a shell reads in another way than systemd",
		plain + "\n[Unit]\nConditionHost=a":               "ConditionHost= decides whether the job runs",
		"ExecStart=/bin/a " + strings.Repeat("x", 1000):   "cron takes no command so long: put it in a script",
	} {
		fix := newFixture(t, crontab.Vixie, nightly, service)
		vdbtest.File(t, fix.dir, "/etc/vars", "A=1 # one\n")

		got := fix.convert(t, migration.ExitBlocked)
		contains(t, got, "\n  backup.timer: ", want, migration.BlockedText)

		if fix.text(t, backup) != none || !fix.enabled(link+"backup.timer") {
			t.Errorf("%q: run() with something in the way changed the system", service)
		}
	}

	for timer, want := range map[string]string{
		"OnCalendar=never":                   "OnCalendar=never is no calendar that glus can follow",
		"OnBootSec=5 fortnights":             "OnBootSec=5 fortnights is no time that glus can follow",
		"Persistent=true":                    "has no time to run",
		nightly + "\nOnClockChange=true":     "OnClockChange= changes what the job does",
		nightly + "\nUnit=multi-user.target": "starts multi-user.target, which is no service of the system",
	} {
		fix := newFixture(t, crontab.Vixie, timer, plain)
		contains(t, fix.convert(t, migration.ExitBlocked), "\n  backup.timer: "+want+"\n")
	}
}

func TestConvertUnderSystemd(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, crontab.Fcron, nightly, plain)
	vdbtest.File(t, fix.dir, unitsDir+"logrotate.timer", "")
	vdbtest.Link(t, fix.dir, link+"logrotate.timer", unitsDir+"logrotate.timer")
	vdbtest.File(t, fix.dir, crontab.Main, "0 1 * * * root /opt/old\n")

	got := fix.convert(t, cli.ExitOK)
	contains(t, got,
		"Cron: fcron\n", "\n  backup, for backup.timer: &reset,erroronlymail 10 2 * * *, as root: /opt/backup.sh\n",
		"which it runs from now on:\n  /etc/crontab:1\n", "name them to convert them:\n  logrotate.timer\n",
		"fcron runs 1 job of timers now, and systemd does not start them\n",
	)

	const want = head + "&reset,erroronlymail 10 2 * * * root " + exports + "cd / || exit; /opt/backup.sh\n"
	if text := fix.text(t, backup); text != want {
		t.Errorf("the table =\n%s\nwant\n%s", text, want)
	}

	const steps = "systemctl daemon-reload\nsystemctl start fcron.service\nbuilder -i\nsystemctl stop backup.timer\n"

	calls, err := os.ReadFile(fix.called)
	if err != nil || string(calls) != steps {
		t.Errorf("the programs got\n%s%v\nwant\n%s", calls, err, steps)
	}

	if fix.enabled(link+"backup.timer") || !fix.enabled(link+"logrotate.timer") ||
		!fix.enabled(multiUser+"fcron.service") {
		t.Error("run() left the timer enabled, disabled another one or did not enable fcron")
	}

	if got = fix.convert(t, cli.ExitOK); !strings.HasSuffix(got, "Nothing to convert\n") {
		t.Errorf("another run =\n%s", got)
	}
}

func TestAFailureLeavesTheTimers(t *testing.T) {
	t.Parallel()

	for _, step := range []string{"start", "stop", "builder"} {
		fix := newFixture(t, crontab.Fcron, nightly, plain)
		if step == "builder" {
			fix.opts.builder = "/none"
		} else {
			fix.opts.systemctl = fakeprogram.Write(t, t.TempDir(), "systemctl", "[ $1 != "+step+" ]")
		}

		fix.convert(t, migration.ExitBlocked)

		if !fix.enabled(link + "backup.timer") {
			t.Errorf("a failure of %s disabled the timer", step)
		}
	}
}

func TestConvertUnderOpenRC(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, crontab.Dcron, nightly, plain)

	err := os.RemoveAll(filepath.Join(fix.dir, initsys.SystemdBooted))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Dir(t, fix.dir, initsys.Runlevels+"/default")
	vdbtest.File(t, fix.dir, initsys.Scripts+"/dcron", "")

	contains(t, fix.convert(t, cli.ExitOK), "once it starts: rc-service dcron start")

	target, err := os.Readlink(filepath.Join(fix.dir, initsys.Runlevels, "default", "dcron"))
	if err != nil || target != initsys.Scripts+"/dcron" || fix.enabled(fix.called) {
		t.Errorf("the link of dcron = %q, %v", target, err)
	}

	if text := fix.text(t, crontab.Dir+"/cron.update"); text != "backup\n" {
		t.Errorf("cron.update = %q", text)
	}

	fix.opts.cron = crontab.SystemdCron
	contains(t, fix.convert(t, migration.ExitBlocked), "systemd-cron needs that systemd runs the system")
}

// TestJobsOfTheTablesStay does not write again a job that the cron has, as after glus cron2systemd.
func TestJobsOfTheTablesStay(t *testing.T) {
	t.Parallel()

	const line = "&dayor 0 4 1 * 1 web /opt/send --to \"me\" | cat\n"

	fix := newFixture(t, crontab.Fcron,
		"OnCalendar=Mon *-*-* 04:00:00\nOnCalendar=*-*-01 04:00:00",
		"User=web\nWorkingDirectory=-~\nEnvironmentFile=/etc/vars\nExecStart=/bin/sh -c ${CRON_COMMAND}")
	vdbtest.File(t, fix.dir, "/etc/vars", `CRON_COMMAND="/opt/send --to \"me\" | cat"`+"\n")
	vdbtest.File(t, fix.dir, "/var/spool/fcron/root.orig", line+line)
	fix.unit(t, "other", "OnUnitActiveSec=2h", "WorkingDirectory=-~\nExecStart=/bin/sh -c \"a; b\"")
	vdbtest.File(t, fix.dir, "/var/spool/fcron/web.orig", "@ 2h a; b\n")

	got := fix.convert(t, cli.ExitOK)
	contains(t, got, "in the tables of fcron already:\n  backup.timer\n", "\n  other, for other.timer: @reset")

	if fix.text(t, backup) != none || fix.enabled(link+"backup.timer") {
		t.Errorf("run() wrote a job of a table again:\n%s", got)
	}
}

func TestTablesOfOthersStay(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, crontab.Cronie, nightly, plain)
	vdbtest.File(t, fix.dir, backup, "0 1 * * * root /bin/own\n")
	fix.unit(t, "a.b", nightly, plain)
	fix.unit(t, "a-b", nightly, plain)

	contains(
		t,
		fix.convert(t, migration.ExitBlocked),
		"Tables that glus did not write",
		"\n  /etc/cron.d/backup, for backup.timer\n",
		"\n  /etc/cron.d/a-b, for a.b.timer\n",
	)

	fix.opts.skip = map[string]bool{"backup.timer": true, "a.b.timer": true}
	fix.opts.pretend = true

	got := fix.convert(t, cli.ExitOK)
	if !strings.HasSuffix(got, migration.PretendText) || fix.text(t, crontab.Dir+"/a-b") != none {
		t.Errorf("run() with --pretend =\n%s", got)
	}
}

func TestTimersByName(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, crontab.Vixie, nightly, plain)
	vdbtest.File(t, fix.dir, unitsDir+"trim@.timer", "[Timer]\nOnCalendar=weekly\nPersistent=yes\nWakeSystem=yes\n")
	vdbtest.File(t, fix.dir, unitsDir+"trim@.service", "[Unit]\nConditionACPower=true\nOnFailure=page.service\n"+
		"[Service]\nProtectHome=yes\nPrivateTmp=no\nExecStart=/bin/trim %i\n")

	fix.opts.timers = []string{"trim@all.timer", "none.timer"}
	contains(t, fix.convert(t, migration.ExitBlocked), "Timers that the system does not have:\n  none.timer\n")

	fix.opts.timers = fix.opts.timers[:1]
	got := fix.convert(t, cli.ExitOK)
	contains(t, got, "are lost:\n  trim@all.timer: ConditionACPower, OnFailure, ProtectHome, WakeSystem\n",
		"and cron does not:\n  trim@all.timer\n", "mails even when they end well:\n  trim@all.timer\n",
		"name them to convert them:\n  backup.timer\n")
	contains(t, fix.text(t, crontab.Dir+"/trim-all"), "\n0 0 * * 1 root cd / || exit; /bin/trim all\n")
}

func TestFcronThatDoesNotReadTheTables(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, crontab.Fcron, nightly, plain)

	err := os.Remove(filepath.Join(fix.dir, systab))
	if err != nil {
		t.Fatal(err)
	}

	contains(t, fix.convert(t, migration.ExitBlocked), "which is not there", "\n  "+systab+"\n")
}

func TestLongCommands(t *testing.T) {
	t.Parallel()

	for cron, status := range map[string]int{
		crontab.Fcron: migration.ExitBlocked, crontab.Vixie: migration.ExitBlocked,
		crontab.Dcron: migration.ExitBlocked, crontab.Cronie: cli.ExitOK,
	} {
		fix := newFixture(t, cron, nightly, plain+" "+strings.Repeat("x", 1000))

		got := fix.convert(t, status)
		if strings.Contains(got, cron+" takes no command so long") != (status == migration.ExitBlocked) {
			t.Errorf("%s with a long command =\n%s", cron, got)
		}
	}
}

func TestMail(t *testing.T) {
	t.Parallel()

	for service, want := range map[string]string{
		plain + "\n[Unit]\nOnSuccess=cron-mail@%n:Success:nonempty.service": "&reset 10",
		"Environment=MAILTO=\n" + plain:                                     "&reset,mail(false) 10",
	} {
		fix := newFixture(t, crontab.Fcron, nightly, service)
		fix.convert(t, cli.ExitOK)
		contains(t, fix.text(t, backup), want)
	}
}

func TestTheCronThatRunsTheJobs(t *testing.T) {
	t.Parallel()

	cron := func(name string, starts bool) crontab.Cron { return crontab.Cron{Name: name, Starts: starts} }
	idle, daemon := cron(crontab.Fcron, false), cron(crontab.Cronie, true)
	timers := cron(crontab.SystemdCron, true)

	for _, test := range []struct {
		asked, want, problem string
		installed            []crontab.Cron
		openRC               bool
	}{
		{asked: "", want: crontab.Cronie, problem: "", installed: []crontab.Cron{daemon, timers, idle}, openRC: false},
		{asked: "", want: crontab.SystemdCron, problem: "", installed: []crontab.Cron{timers, idle}, openRC: false},
		{asked: "", want: crontab.Fcron, problem: "", installed: []crontab.Cron{timers, idle}, openRC: true},
		{asked: "", want: crontab.Fcron, problem: "", installed: []crontab.Cron{idle}, openRC: false},
		{asked: crontab.Fcron, want: crontab.Fcron, problem: "", installed: []crontab.Cron{daemon, idle}, openRC: false},
		{asked: "", want: "", problem: "no cron that glus knows is installed", installed: nil, openRC: false},
		{asked: crontab.Dcron, want: "", problem: "dcron is not installed", installed: []crontab.Cron{daemon}, openRC: false},
		{
			asked: "", want: "", problem: "which cron runs the jobs, of fcron, dcron",
			installed: []crontab.Cron{idle, cron(crontab.Dcron, false)}, openRC: false,
		},
	} {
		got, err := choose(test.installed, test.asked, !test.openRC)
		if got.Name != test.want || err == nil != (test.problem == "") ||
			err != nil && !strings.HasSuffix(err.Error(), test.problem) {
			t.Errorf(
				"choose(%+v, %q) = %+v, %v; want %q, %q",
				test.installed,
				test.asked,
				got,
				err,
				test.want,
				test.problem,
			)
		}
	}
}

func TestParse(t *testing.T) {
	t.Parallel()

	for args, want := range map[string]int{
		"--help":     cli.ExitOK,
		"--cron at":  cli.ExitUsage,
		"--skip a/b": cli.ExitUsage,
	} {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), strings.Fields(args), &stdout, &stderr)
		if status != want ||
			!strings.Contains(stdout.String()+stderr.String(), "usage: glus systemd2cron") {
			t.Errorf("Run(%s) = %d, %q; want %d", args, status, stderr.String(), want)
		}
	}

	opts, err := parse([]string{"-p", "--cron", crontab.Fcron, "backup", "--skip", "a.timer", "b.timer"})
	if err != nil || !opts.pretend || opts.cron != crontab.Fcron || !opts.skip["a.timer"] ||
		!reflect.DeepEqual(opts.timers, []string{"backup.timer", "b.timer"}) {
		t.Errorf("parse() = %+v, %v", opts, err)
	}
}
