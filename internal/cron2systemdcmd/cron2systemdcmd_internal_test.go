package cron2systemdcmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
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
	rootTable = "/var/spool/fcron/root.orig"
	unitsDir  = "/usr/lib/systemd/system/"
	backup    = initsys.Units + "/backup"
	multiUser = initsys.Units + "/multi-user.target.wants/"
	none      = "none"
	nightly   = "10 2 * * * /opt/backup.sh\n"
)

// fixture is a system whose cron is fcron, which OpenRC starts.
type fixture struct {
	opts *options
	dir  string
	// called holds the arguments of the fake systemctl.
	called string
}

func newFixture(t *testing.T, table string) *fixture {
	t.Helper()

	dir := t.TempDir()
	called := filepath.Join(t.TempDir(), "called")
	fix := &fixture{
		dir: dir, called: called,
		opts: &options{
			skip: map[string]bool{}, cron: "", root: dir, pretend: false,
			systemctl: fakeprogram.Write(t, t.TempDir(), "systemctl", `echo "$@" >> `+called),
		},
	}

	fix.install(t, crontab.Fcron)
	vdbtest.Link(t, dir, initsys.Runlevels+"/default/fcron", initsys.Scripts+"/fcron")
	vdbtest.File(t, dir, "/etc/passwd", "root:x:0:0::/root:/bin/sh\nweb:x:80:80::/srv:/bin/false\n")
	fix.table(t, rootTable, table, 0o600)

	return fix
}

// install installs the cron called name.
func (f *fixture) install(t *testing.T, name string) {
	t.Helper()

	vdbtest.File(t, f.dir, initsys.Scripts+"/"+name, "")
	vdbtest.File(t, f.dir, unitsDir+name+".service", "[Install]\nWantedBy=multi-user.target\n")
}

func (f *fixture) table(t *testing.T, name, content string, mode os.FileMode) {
	t.Helper()

	vdbtest.File(t, f.dir, name, content)

	err := os.Chmod(filepath.Join(f.dir, name), mode)
	if err != nil {
		t.Fatal(err)
	}
}

// boot has systemd run the system, with fcron and the processes in its service.
func (f *fixture) boot(t *testing.T, processes ...string) {
	t.Helper()

	vdbtest.Dir(t, f.dir, initsys.SystemdBooted)
	vdbtest.Link(t, f.dir, multiUser+"fcron.service", unitsDir+"fcron.service")
	vdbtest.File(t, f.dir, "/proc/1/cgroup", "0::/init.scope\n")
	vdbtest.File(t, f.dir, "/proc/uptime", "")

	for index, name := range processes {
		dir := "/proc/10" + string(rune('0'+index))
		vdbtest.File(t, f.dir, dir+"/cgroup", "0::/system.slice/fcron.service\n")
		vdbtest.File(t, f.dir, dir+"/comm", name+"\n")
	}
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

func TestConvertWritesAServiceAndATimer(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	got := fix.convert(t, cli.ExitOK)

	const (
		heading = "# Written by glus cron2systemd from " + rootTable + ":1 of fcron\n[Unit]\n" +
			"Description=Job of cron in " + rootTable + ":1\n\n"
		service = heading + "[Service]\nType=oneshot\nUser=root\nSyslogFacility=cron\n" +
			"WorkingDirectory=-~\nKillMode=process\nIgnoreSIGPIPE=false\nExecStart=/bin/sh -c /opt/backup.sh\n"
		timer = heading + "[Timer]\nOnCalendar=*-*-* 02:10:00\n\n[Install]\nWantedBy=timers.target\n"
	)

	if text := fix.text(t, backup+".service"); text != service {
		t.Errorf("the service =\n%s\nwant\n%s", text, service)
	}

	if text := fix.text(t, backup+".timer"); text != timer {
		t.Errorf("the timer =\n%s\nwant\n%s", text, timer)
	}

	target, err := os.Readlink(filepath.Join(fix.dir, timersWants, "backup.timer"))
	if err != nil || target != backup+".timer" {
		t.Errorf("the link of the timer = %q, %v", target, err)
	}

	for _, want := range []string{
		"Cron: fcron\n",
		"  backup.timer, for " + rootTable + ":1: OnCalendar=*-*-* 02:10:00, as root: /opt/backup.sh\n",
		"only goes to the journal", "1 timer runs its job once systemd starts the system; until then, fcron goes on\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("run() lacks %q:\n%s", want, got)
		}
	}

	// OpenRC runs the system: systemctl has nobody to talk to.
	_, err = os.Lstat(fix.called)
	if err == nil {
		t.Error("run() under OpenRC called systemctl")
	}
}

func TestPretendChangesNothing(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	fix.opts.pretend = true

	got := fix.convert(t, cli.ExitOK)
	if !strings.HasSuffix(got, migration.PretendText) || fix.text(t, backup+".timer") != none {
		t.Errorf("run() with --pretend =\n%s", got)
	}
}

// TestUnitsOfAJob checks lines of the units that glus writes for a line of fcron.
func TestUnitsOfAJob(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		line          string
		service, time []string
	}{
		{
			line:    "&bootrun,jitter(90),nice(5),runas(web) 0 4 * * 1 /opt/backup.sh",
			service: []string{"User=web", "Nice=5"},
			time:    []string{"OnCalendar=Mon *-*-* 04:00:00", "Persistent=true", "RandomizedDelaySec=1m30s"},
		},
		{
			line: "&dayor,timezone(UTC) 0 4 1 * 1 /opt/backup.sh", service: nil,
			time: []string{"OnCalendar=Mon *-*-* 04:00:00 UTC", "OnCalendar=*-*-01 04:00:00 UTC"},
		},
		{line: "@5 2h /opt/backup.sh", service: nil, time: []string{"OnActiveSec=5m", "OnUnitActiveSec=2h"}},
		{line: "@reboot /opt/backup.sh", service: nil, time: []string{"OnBootSec=1min"}},
		{
			line: "SHELL=/bin/bash\nHOME=/srv/%x\nPATH=\"/bin:/opt/a b\"\n0 0 * * * /opt/backup.sh > /dev/null 2>&1",
			service: []string{
				"WorkingDirectory=-/srv/%%x", `Environment="HOME=/srv/%%x"`, `Environment="PATH=/bin:/opt/a b"`,
				`ExecStart=/bin/bash -c "/opt/backup.sh > /dev/null 2>&1"`,
			},
			time: nil,
		},
	} {
		fix := newFixture(t, test.line+"\n")
		fix.convert(t, cli.ExitOK)

		for file, want := range map[string][]string{".service": test.service, ".timer": test.time} {
			text := fix.text(t, backup+file)
			for _, line := range want {
				if !strings.Contains(text, "\n"+line+"\n") {
					t.Errorf("%q: the %s lacks %q:\n%s", test.line, file, line, text)
				}
			}
		}
	}
}

func TestMailWithSystemdCron(t *testing.T) {
	t.Parallel()

	const (
		failure = "OnFailure=cron-mail@%n:Failure.service\n"
		success = "OnSuccess=cron-mail@%n:Success:nonempty.service\n"
	)

	for option, want := range map[string]string{
		"&": failure + success, "&erroronlymail ": failure, "&mail(false) ": "",
	} {
		fix := newFixture(t, option+" "+nightly)
		vdbtest.File(t, fix.dir, unitsDir+"cron-mail@.service", "")

		got := fix.convert(t, cli.ExitOK)
		if text := fix.text(t, backup+".service"); !strings.Contains(text, ":1\n"+want+"\n[Service]") ||
			strings.Contains(got, "journal") {
			t.Errorf("%q: the service =\n%s", option, text)
		}
	}
}

// TestSecretsStayPrivate keeps what may be a secret out of the units, which systemd shows to every user, when the
// table did not show it either.
func TestSecretsStayPrivate(t *testing.T) {
	t.Parallel()

	const (
		hidden = "CRON_COMMAND=\"/usr/bin/curl -u me:\\\"key\\\" \\$URL\"\nTOKEN=\"abc\"\n"
		line   = "TOKEN=abc\n0 1 * * * /usr/bin/curl -u me:\"key\" $URL\n"
	)

	fix := newFixture(t, line)
	got := fix.convert(t, cli.ExitOK)
	service := fix.text(t, initsys.Units+"/curl.service")
	file := initsys.Units + "/curl.service.env"

	if strings.Contains(got+service, "key") || strings.Contains(got+service, "abc") ||
		!strings.Contains(service, "\nEnvironmentFile="+file+"\nExecStart=/bin/sh -c ${CRON_COMMAND}\n") {
		t.Errorf("the output and the service show the secrets:\n%s\n%s", got, service)
	}

	info, err := os.Stat(filepath.Join(fix.dir, file))
	if err != nil || info.Mode().Perm() != 0o600 || fix.text(t, file) != hidden {
		t.Errorf("the file of the secrets = %v, %v:\n%s", info, err, fix.text(t, file))
	}

	// Everybody can read this one, and nothing is left of the file.
	fix.table(t, rootTable, line, 0o644)
	fix.convert(t, cli.ExitOK)

	service = fix.text(t, initsys.Units+"/curl.service")
	if !strings.Contains(service, `ExecStart=/bin/sh -c "/usr/bin/curl -u me:\"key\" $$URL"`) ||
		fix.text(t, file) != none {
		t.Errorf("the service of a table that everybody reads =\n%s", service)
	}
}

func TestPlainCommands(t *testing.T) {
	t.Parallel()

	for text, plain := range map[string]bool{
		"/opt/backup.sh":                                            true,
		"/usr/bin/glus update --quiet":                              true,
		"test -x /usr/sbin/run-crons && /usr/sbin/run-crons":        true,
		"[ -x /opt/a ] && nice -n 19 /opt/a >> /var/log/a.log 2>&1": true,
		"cd /srv/web; php artisan":                                  true,
		"/usr/bin/mysqldump -psecret":                               false,
		"/usr/bin/mysqldump --password=secret":                      false,
		"/usr/bin/sshpass -p secret /opt/a":                         false,
		"/usr/bin/curl https://example.org/key":                     false,
		"KEY=a /opt/a":                                              false,
		"/opt/a $(cat /etc/key)":                                    false,
	} {
		if got := plainCommand.MatchString(text); got != plain {
			t.Errorf("plainCommand of %q = %v; want %v", text, got, plain)
		}
	}
}

func TestNamesOfTheUnits(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly+"0 3 * * * /opt/backup.sh\n0 4 * * * /usr/bin/php /srv/web/cron.php\n"+
		"0 5 * * * sync\n0 6 * * * $RUN\n0 7 * * * test -x /usr/sbin/tidy && /usr/sbin/tidy\n"+
		"0 8 * * * cd /srv/web; php artisan\n")
	vdbtest.File(t, fix.dir, systabText, systabHeading)
	fix.table(t, crontab.Dir+"/mail queue", "0 8 * * * /opt/a\n0 9 * * * /opt/b\n", 0o644)
	// A unit that glus did not write keeps its name.
	vdbtest.File(t, fix.dir, unitsDir+"backup.service", "[Service]\n")

	got := fix.convert(t, cli.ExitOK)
	for _, want := range []string{
		"backup-2.timer, for " + rootTable + ":1:", "backup-3.timer, for " + rootTable + ":2:",
		"cron.timer, for " + rootTable + ":3:", "sync.timer, for " + rootTable + ":4:",
		"RUN.timer, for " + rootTable + ":5:", "tidy.timer, for " + rootTable + ":6:",
		"php.timer, for " + rootTable + ":7:",
		"mail-queue.timer, for /etc/cron.d/mail queue:1:", "mail-queue-2.timer, for /etc/cron.d/mail queue:2:",
	} {
		if !strings.Contains(got, "\n  "+want) {
			t.Errorf("run() lacks %q:\n%s", want, got)
		}
	}

	// Another run finds its own units, and writes them again.
	if again := fix.convert(t, cli.ExitOK); again != got {
		t.Errorf("another run =\n%s\nwant\n%s", again, got)
	}

	fix.table(t, rootTable, nightly, 0o600)

	if got = fix.convert(t, cli.ExitOK); !strings.Contains(got, "in no table now:\n  RUN.timer\n  backup-3.timer\n") {
		t.Errorf("run() without some jobs =\n%s", got)
	}
}

func TestConvertUnderSystemd(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly+"@reboot /opt/up\n")
	fix.boot(t, "fcron")

	got := fix.convert(t, cli.ExitOK)
	if !strings.HasSuffix(got, "2 timers run their jobs now, and systemd does not start fcron\n") {
		t.Errorf("run() =\n%s", got)
	}

	content, err := os.ReadFile(fix.called)
	if want := "daemon-reload\nrestart backup.timer\nstop fcron.service\n"; err != nil || string(content) != want {
		t.Errorf("systemctl got %q, %v; want %q", content, err, want)
	}

	_, err = os.Lstat(filepath.Join(fix.dir, multiUser, "fcron.service"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fcron still starts: %v", err)
	}
}

func TestAFailureOfSystemctlLeavesTheCron(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	fix.boot(t, "fcron")
	fix.opts.systemctl = fakeprogram.Write(t, t.TempDir(), "systemctl", "[ $1 != restart ]")

	got := fix.convert(t, migration.ExitBlocked)

	_, err := os.Lstat(filepath.Join(fix.dir, multiUser, "fcron.service"))
	if err != nil || !strings.Contains(got, "systemctl restart: exit status 1") {
		t.Errorf("run() with a systemctl that fails, %v =\n%s", err, got)
	}
}

func TestWhatIsInTheWay(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly+"%daily * 3-5 /opt/tidy\n")
	fix.boot(t, "fcron", "fcron", "backup.sh")

	got := fix.convert(t, migration.ExitBlocked)
	for _, want := range []string{
		"In the way: Lines that glus cannot follow", "\n  " + rootTable + ":2: runs once in each period",
		"In the way: Jobs that fcron runs now", "\n  101 fcron\n  102 backup.sh\n", migration.BlockedText,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("run() lacks %q:\n%s", want, got)
		}
	}

	if fix.text(t, backup+".timer") != none {
		t.Error("run() with something in the way wrote a timer")
	}

	fix.opts.pretend = true
	if got = fix.convert(t, migration.ExitBlocked); !strings.HasSuffix(got, migration.PretendText) {
		t.Errorf("run() with --pretend =\n%s", got)
	}
}

func TestSkipLeavesALineWithoutATimer(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly+"%daily * 3-5 /opt/tidy\n0 1 * * * /opt/kept\n")
	fix.opts.skip = map[string]bool{rootTable + ":1": true, rootTable + ":2": true, rootTable + ":9": true}

	got := fix.convert(t, cli.ExitOK)
	if strings.Contains(got, "backup") || !strings.Contains(got, "kept.timer") ||
		!strings.Contains(got, "Lines of --skip that have no job:\n  "+rootTable+":9\n") {
		t.Errorf("run() with --skip =\n%s", got)
	}
}

func TestInputOfAJob(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.install(t, crontab.Cronie)
	fix.opts.cron = crontab.Cronie
	fix.table(t, crontab.Main, "0 1 * * * root /opt/backup.sh%one%two\n", 0o644)
	fix.convert(t, cli.ExitOK)

	const want = "StandardInput=data\nStandardInputData=b25lCnR3bwo=\nExecStart=/bin/sh -c /opt/backup.sh\n"
	if text := fix.text(t, backup+".service"); !strings.HasSuffix(text, want) {
		t.Errorf("the service of a job with an input =\n%s", text)
	}

	fix.table(t, crontab.Main, "0 1 * * * root /opt/send me:key%one\n", 0o600)

	if got := fix.convert(t, migration.ExitBlocked); !strings.Contains(got, "not every user may see") {
		t.Errorf("run() with a private input =\n%s", got)
	}
}

func TestSystemdCronKeepsItsTables(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	vdbtest.File(t, fix.dir, unitsDir+crontab.Target, "")
	vdbtest.Link(t, fix.dir, multiUser+crontab.Target, unitsDir+crontab.Target)
	vdbtest.File(t, fix.dir, systabText, systabHeading)
	fix.table(t, crontab.Main, "*/10 * * * * root /usr/sbin/run-crons\n&nice(5) 0 1 * * * root /opt/own\n", 0o644)

	got := fix.convert(t, cli.ExitOK)
	for _, want := range []string{
		"\n  own.timer, ", "\n  backup.timer, ", "\nsystemd-cron runs 1 job of the tables that it reads",
		"as systemd-cron does by itself: remove them:\n  /etc/crontab:1\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("run() with systemd-cron lacks %q:\n%s", want, got)
		}
	}
}

func TestNotes(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "&serial,exesev(true) "+nightly+"@ 1d /opt/long\n")

	got := fix.convert(t, cli.ExitOK)
	for _, want := range []string{
		"are lost:\n  " + rootTable + ":1: exesev, serial\n", "each start of the system begins it again:\n  long.timer\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("run() lacks %q:\n%s", want, got)
		}
	}
}

func TestTheCronToConvert(t *testing.T) {
	t.Parallel()

	cron := func(name string, starts bool) crontab.Cron { return crontab.Cron{Name: name, Starts: starts} }

	for _, test := range []struct {
		asked, want, problem string
		installed            []crontab.Cron
	}{
		{asked: "", want: "", problem: "no cron that glus knows is installed", installed: nil},
		{
			asked: "", want: crontab.Fcron, problem: "",
			installed: []crontab.Cron{
				cron(crontab.Fcron, true), cron(crontab.SystemdCron, true), cron(crontab.Cronie, false),
			},
		},
		{
			asked: "", want: "", problem: "whose tables to convert, of fcron, cronie",
			installed: []crontab.Cron{cron(crontab.Fcron, false), cron(crontab.Cronie, false)},
		},
		{
			asked: "", want: "", problem: "which one to convert, of fcron, cronie",
			installed: []crontab.Cron{cron(crontab.Fcron, true), cron(crontab.Cronie, true)},
		},
		{
			asked: "", want: crontab.SystemdCron, problem: "",
			installed: []crontab.Cron{cron(crontab.SystemdCron, true), cron(crontab.Fcron, false)},
		},
		{asked: crontab.Dcron, want: crontab.Dcron, problem: "", installed: nil},
	} {
		got, err := choose(test.installed, test.asked)
		if got != test.want || err == nil != (test.problem == "") ||
			err != nil && !strings.HasSuffix(err.Error(), test.problem) {
			t.Errorf(
				"choose(%+v, %q) = %q, %v; want %q, %q",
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

func TestNothingToConvert(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "# nothing\n")
	if got := fix.convert(t, cli.ExitOK); !strings.HasSuffix(got, "Nothing to convert\n") {
		t.Errorf("run() without jobs =\n%s", got)
	}

	vdbtest.Dir(t, fix.dir, initsys.SystemdBooted)
	vdbtest.File(t, fix.dir, unitsDir+crontab.Target, "")
	vdbtest.Link(t, fix.dir, multiUser+crontab.Target, unitsDir+crontab.Target)

	const want = "systemd-cron makes timers of the tables of cron already: nothing to convert\n" +
		"fcron is installed and does not start; --cron fcron converts its tables\n"
	if got := fix.convert(t, cli.ExitOK); got != want {
		t.Errorf("run() with systemd-cron = %q; want %q", got, want)
	}

	fix.opts.root = path.Join(fix.dir, none)
	fix.convert(t, cli.ExitIncomplete)
}

func TestParse(t *testing.T) {
	t.Parallel()

	for args, want := range map[string]int{
		"--help":                  cli.ExitOK,
		"--cron systemd-cron":     cli.ExitUsage,
		"--cron at":               cli.ExitUsage,
		"--skip backup":           cli.ExitUsage,
		"--skip --dry-run":        cli.ExitUsage,
		"--skip /etc/crontab:1 x": cli.ExitUsage,
	} {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), strings.Fields(args), &stdout, &stderr)
		if status != want || !strings.Contains(stdout.String()+stderr.String(), "usage: glus cron2systemd") {
			t.Errorf("Run(%s) = %d, %q; want %d", args, status, stderr.String(), want)
		}
	}

	opts, err := parse([]string{"-p", "--cron", crontab.Fcron, "--skip", "/etc/crontab:3"})
	if err != nil || !opts.pretend || opts.cron != crontab.Fcron || !opts.skip["/etc/crontab:3"] {
		t.Errorf("parse() = %+v, %v", opts, err)
	}
}

// systabText is the table that fcron makes of those of the system, which begins with systabHeading.
const (
	systabText    = "/var/spool/fcron/systab.orig"
	systabHeading = "# WARNING!!!  DO NOT EDIT THIS FILE!!! #\n"
)

// systemdCron has systemd-cron start with the system.
func (f *fixture) systemdCron(t *testing.T) {
	t.Helper()

	vdbtest.File(t, f.dir, unitsDir+crontab.Target, "")
	vdbtest.Link(t, f.dir, multiUser+crontab.Target, unitsDir+crontab.Target)
}

// TestLinesThatSystemdCronCannotRun writes the timers of the lines that fcron runs and that systemd-cron refuses in
// the same tables: those without a user, and those with times that only fcron takes.
func TestLinesThatSystemdCronCannotRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.systemdCron(t)
	fix.table(t, systabText, systabHeading, 0o600)
	fix.table(t, crontab.Main, "30 4 * * * /opt/alone\n0 5 * * * /opt/words -a -b\n0 22-3 * * * root /opt/range\n"+
		"0 6 * * * root /opt/shared\n", 0o644)

	got := fix.convert(t, cli.ExitOK)
	for _, want := range []string{"alone.timer", "words.timer", "range.timer", "systemd-cron runs 1 job of"} {
		if !strings.Contains(got, want) {
			t.Errorf("run() lacks %q:\n%s", want, got)
		}
	}
}

// TestTableThatStaysWithSystemdCron gives no timer the name of a table that systemd-cron reads, since systemd-cron
// passes over the table then.
func TestTableThatStaysWithSystemdCron(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.systemdCron(t)
	fix.table(t, systabText, systabHeading, 0o600)
	fix.table(t, crontab.Dir+"/package", "0 1 * * * root /opt/shared\n&nice(5) 0 2 * * * root /opt/own\n", 0o644)

	got := fix.convert(t, cli.ExitOK)
	if !strings.Contains(got, "systemd-cron runs 1 job of") || fix.text(t, initsys.Units+"/package.timer") != none {
		t.Errorf("run() =\n%s", got)
	}
}

// TestTableWithATimerOfItsPackage writes the timers of a table that systemd-cron passes over, since a package has a
// timer called as it, which does not start.
func TestTableWithATimerOfItsPackage(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.install(t, crontab.Cronie)
	fix.systemdCron(t)
	fix.opts.cron = crontab.Cronie
	vdbtest.File(t, fix.dir, unitsDir+"package.timer", "[Timer]\nOnCalendar=daily\n")
	fix.table(t, crontab.Dir+"/package", "0 1 * * * root /opt/a\n", 0o644)

	if got := fix.convert(t, cli.ExitOK); !strings.Contains(got, "package-2.timer") {
		t.Errorf("run() =\n%s", got)
	}
}

// TestSystabOfItsOwn reads the table of the system of fcron when no script makes it from the others, as emerge --config
// installs it without USE=system-crontab.
func TestSystabOfItsOwn(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	fix.table(
		t,
		systabText,
		"!serial(true)\n*/10 * * * * /usr/bin/test -x /usr/sbin/run-crons && /usr/sbin/run-crons\n!serial(false)\n",
		0o600,
	)
	vdbtest.File(t, fix.dir, "/etc/cron.d/package", "0 1 * * * root /opt/never\n")

	got := fix.convert(t, cli.ExitOK)
	if !strings.Contains(got, "run-crons.timer") || strings.Contains(got, "/opt/never") {
		t.Errorf("run() =\n%s", got)
	}

	if text := fix.text(t, initsys.Units+"/run-crons.timer"); text == none {
		t.Error("the job of systab has no timer")
	}
}

// TestVariableOfAPrivateTable keeps a variable of a private table, which fcron gives to the jobs of the others too, out
// of what every user may read.
func TestVariableOfAPrivateTable(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.table(t, systabText, systabHeading, 0o600)
	fix.table(t, crontab.Dir+"/a", "TOKEN=abc\n0 1 * * * root /opt/a\n", 0o600)
	fix.table(t, crontab.Dir+"/b", "0 2 * * * root /opt/b\n", 0o644)
	fix.convert(t, cli.ExitOK)

	secrets := initsys.Units + "/b.service.env"

	info, err := os.Stat(filepath.Join(fix.dir, secrets))
	if err != nil || info.Mode().Perm() != 0o600 || !strings.Contains(fix.text(t, secrets), `TOKEN="abc"`) ||
		strings.Contains(fix.text(t, initsys.Units+"/b.service"), "abc") {
		t.Errorf("the service =\n%s\nits file %v, %v:\n%s", fix.text(t, initsys.Units+"/b.service"), info, err,
			fix.text(t, secrets))
	}
}

// TestTablesThatCronRefuses starts no job of a table that cron passes over for its mode.
func TestTablesThatCronRefuses(t *testing.T) {
	t.Parallel()

	const (
		shared = crontab.Dir + "/a"
		own    = crontab.Users + "/root"
	)

	for _, test := range []struct {
		cron, table string
		mode        os.FileMode
	}{
		{crontab.Cronie, shared, 0o664},
		{crontab.Cronie, shared, 0o755},
		{crontab.Vixie, shared, 0o664},
		{crontab.Vixie, own, 0o644},
	} {
		fix := newFixture(t, "")
		fix.install(t, test.cron)
		fix.opts.cron = test.cron
		fix.table(t, test.table, "0 1 * * * root /opt/a\n", test.mode)

		if got := fix.convert(t, migration.ExitBlocked); !strings.Contains(got, "\n  "+test.table+":1: ") {
			t.Errorf("%s: run() with %s of mode %o =\n%s", test.cron, test.table, test.mode, got)
		}
	}
}

// TestUserWithADotAndSystemdCron writes the timers of a table that cronie reads and systemd-cron does not.
func TestUserWithADotAndSystemdCron(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.install(t, crontab.Cronie)
	fix.systemdCron(t)
	fix.opts.cron = crontab.Cronie
	vdbtest.File(t, fix.dir, "/etc/passwd", "root:x:0:0::/root:/bin/sh\njohn.doe:x:1000:1000::/home/john:/bin/sh\n")
	fix.table(t, crontab.Users+"/john.doe", nightly, 0o600)

	if got := fix.convert(t, cli.ExitOK); !strings.Contains(got, "backup.timer, for "+crontab.Users+"/john.doe:1:") {
		t.Errorf("run() =\n%s", got)
	}
}

// TestWhatSystemdRefuses blocks the jobs whose units systemd would not load.
func TestWhatSystemdRefuses(t *testing.T) {
	t.Parallel()

	for _, table := range []string{
		"CRON_TZ=UTC0\n0 1 * * * root /opt/a\n",
		"CRON_TZ=CET-1CEST\n0 1 * * * root /opt/a\n",
		"CRON_TZ=:Europe/Madrid\n0 1 * * * root /opt/a\n",
		"CRON_TZ=Nowhere/City\n0 1 * * * root /opt/a\n",
		"0 1 * * * root /opt/a /srv/espa\xf1a\n",
		"DIR=/srv/espa\xf1a\n0 1 * * * root /opt/a\n",
	} {
		fix := newFixture(t, "")
		fix.install(t, crontab.Cronie)
		fix.opts.cron = crontab.Cronie
		vdbtest.File(t, fix.dir, "/usr/share/zoneinfo/Europe/Madrid", "TZif")
		fix.table(t, crontab.Main, table, 0o644)

		got := fix.convert(t, migration.ExitBlocked)
		if !strings.Contains(got, "In the way: Jobs that systemd cannot run") {
			t.Errorf("run() of %q =\n%s", table, got)
		}
	}
}

// TestZonesThatSystemdTakes lets through the zones of the system.
func TestZonesThatSystemdTakes(t *testing.T) {
	t.Parallel()

	for _, zone := range []string{"Europe/Madrid", "UTC"} {
		fix := newFixture(t, "")
		fix.install(t, crontab.Cronie)
		fix.opts.cron = crontab.Cronie
		vdbtest.File(t, fix.dir, "/usr/share/zoneinfo/Europe/Madrid", "TZif")
		fix.table(t, crontab.Main, "CRON_TZ="+zone+"\n0 1 * * * root /opt/a\n", 0o644)
		fix.convert(t, cli.ExitOK)
	}
}

// TestVariablesOfAPublicTable keeps in the service the variables of a table that every user may read.
func TestVariablesOfAPublicTable(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.install(t, crontab.Cronie)
	fix.opts.cron = crontab.Cronie
	fix.table(t, crontab.Main, "BACKUP_DIR=/srv/copies\n0 1 * * * root /opt/backup.sh $BACKUP_DIR\n", 0o644)
	fix.convert(t, cli.ExitOK)

	service := fix.text(t, backup+".service")
	if !strings.Contains(service, "BACKUP_DIR=/srv/copies") {
		t.Errorf("the service lacks the variable of the table:\n%s", service)
	}
}

// TestDaemonWithAnInitScript does not give the units of a job the name of a service that only has an init script, whose
// place they would take when systemd starts the system.
func TestDaemonWithAnInitScript(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.install(t, crontab.Cronie)
	fix.opts.cron = crontab.Cronie
	vdbtest.File(t, fix.dir, initsys.Scripts+"/intranet", "#!/sbin/openrc-run\ncommand=/opt/intranet/daemon\n")
	fix.table(t, crontab.Dir+"/intranet", "0 1 * * * root /opt/intranet/clean\n", 0o644)
	fix.table(t, crontab.Users+"/root", "0 5 * * * /etc/init.d/intranet restart\n", 0o600)

	got := fix.convert(t, cli.ExitOK)
	if !strings.Contains(got, "intranet-2.timer") || !strings.Contains(got, "intranet-3.timer") ||
		fix.text(t, initsys.Units+"/intranet.service") != none {
		t.Errorf("run() =\n%s", got)
	}
}

// TestSecretsOutOfTheNames keeps what a private table holds out of the names of the units, which every user may list,
// and out of the plan.
func TestSecretsOutOfTheNames(t *testing.T) {
	t.Parallel()

	for _, command := range []string{
		"curl -fsS https://example.org/ping/s3cret", "KEY=s3cret sync", "KEY=s3cret /opt/a", "/opt/a\t-p\ts3cret",
	} {
		fix := newFixture(t, "0 1 * * * "+command+"\n")
		if got := fix.convert(t, cli.ExitOK); strings.Contains(got, "s3cret") {
			t.Errorf("run() of %q =\n%s", command, got)
		}
	}
}

// TestOutputToMail logs the output of a job as that of cron, which is all that cron-mail@.service mails when the job
// ends well.
func TestOutputToMail(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	vdbtest.File(t, fix.dir, unitsDir+"cron-mail@.service", "")
	fix.convert(t, cli.ExitOK)

	if text := fix.text(t, backup+".service"); !strings.Contains(text, "\nSyslogFacility=cron\n") {
		t.Errorf("the service =\n%s", text)
	}
}

// TestABackslashThatSystemdCronDrops leaves with systemd-cron a line of /etc/crontab with a "\%", which fcron leaves
// to the shell and systemd-cron reads as "%": with a timer too, the job ran twice.
func TestABackslashThatSystemdCronDrops(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.systemdCron(t)
	fix.table(t, systabText, systabHeading, 0o600)
	fix.table(t, crontab.Main, "0 1 * * * root /opt/dump $(date +\\%F)\n", 0o644)

	got := fix.convert(t, cli.ExitOK)
	if !strings.Contains(got, "systemd-cron runs 1 job of") || fix.text(t, initsys.Units+"/dump.timer") != none {
		t.Errorf("run() =\n%s", got)
	}
}

// TestLinesThatSystemdCronReadsInAnotherWay stops at a line that both fcron and systemd-cron run, each one with
// a command of its own, since the job would have a timer and that of systemd-cron.
func TestLinesThatSystemdCronReadsInAnotherWay(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.systemdCron(t)
	fix.table(t, systabText, systabHeading, 0o600)
	fix.table(t, crontab.Main, "0 1 * * * root /opt/report --format=%d\n", 0o644)

	got := fix.convert(t, migration.ExitBlocked)
	if !strings.Contains(got, "Jobs that systemd-cron also runs, in another way") ||
		!strings.Contains(got, "\n  /etc/crontab:1\n") {
		t.Errorf("run() =\n%s", got)
	}

	fix.opts.skip["/etc/crontab:1"] = true
	fix.convert(t, cli.ExitOK)

	if fix.text(t, initsys.Units+"/report.timer") != none {
		t.Error("the job that --skip leaves to systemd-cron has a timer")
	}
}

// TestSecretsWithBlanksStayOutOfTheNames keeps out of the names of the units, and of the plan, a variable of a private
// table whose quotes hold blanks, one that goes after a "cd", and an address without its protocol.
func TestSecretsWithBlanksStayOutOfTheNames(t *testing.T) {
	t.Parallel()

	for command, want := range map[string]string{
		"KEY='my s3cret' sync":            "sync.timer",
		`KEY="my \" s3cret" /opt/a`:       "a.timer",
		"cd /srv; KEY=s3cret sync":        "sync.timer",
		"curl -fsS example.org/ps/s3cret": "curl.timer",
		"cd /srv && ./bin/run.sh":         "run.timer",
	} {
		fix := newFixture(t, "0 1 * * * "+command+"\n")

		got := fix.convert(t, cli.ExitOK)
		if strings.Contains(got, "s3cret") || !strings.Contains(got, "\n  "+want+", for ") {
			t.Errorf("run() of %q =\n%s", command, got)
		}
	}
}

func TestSystemdCronRunsAtOtherTimes(t *testing.T) {
	t.Parallel()

	const daily = "0 4 * * * root /opt/report\n"

	for _, test := range []struct{ cron, line, where string }{
		{crontab.Cronie, "0 4 1 * 1 root /opt/report\n", "/etc/crontab:1"},
		{crontab.Vixie, "CRON_TZ=UTC\n" + daily, "/etc/crontab:2"},
		{crontab.Vixie, "RANDOM_DELAY=2\n" + daily, "/etc/crontab:2"},
	} {
		t.Run(test.line, func(t *testing.T) {
			t.Parallel()

			fix := newFixture(t, "")
			fix.install(t, test.cron)
			fix.opts.cron = test.cron
			fix.systemdCron(t)
			fix.table(t, crontab.Main, test.line, 0o644)

			got := fix.convert(t, migration.ExitBlocked)
			if !strings.Contains(got, "Jobs that systemd-cron also runs, in another way") ||
				!strings.Contains(got, "\n  "+test.where+"\n") || fix.text(t, initsys.Units+"/report.timer") != none {
				t.Errorf("run() =\n%s", got)
			}
		})
	}
}

func TestKeepOtherEnvironmentFiles(t *testing.T) {
	t.Parallel()

	const other = "MODE=keep\n"

	for _, table := range []string{nightly, "MODE=mine\n" + nightly} {
		fix := newFixture(t, table)
		fix.table(t, backup+envSuffix, other, 0o600)

		got := fix.convert(t, cli.ExitOK)
		if fix.text(t, backup+envSuffix) != other || !strings.Contains(got, "backup-2.timer, ") {
			t.Errorf("run() took another job's environment file for %q:\n%s", table, got)
		}
	}
}

func TestKeepDanglingLinks(t *testing.T) {
	t.Parallel()

	for _, suffix := range []string{".service", ".timer", envSuffix} {
		fix := newFixture(t, nightly)
		vdbtest.Link(t, fix.dir, backup+suffix, "missing")
		fix.convert(t, cli.ExitOK)

		target, err := os.Readlink(filepath.Join(fix.dir, backup+suffix))
		if err != nil || target != "missing" || fix.text(t, backup+"-2.timer") == none {
			t.Errorf("link of %s = %q, %v", suffix, target, err)
		}
	}
}

func TestAChangeAfterThePlan(t *testing.T) {
	t.Parallel()

	const other = "MODE=other\n"

	fix := newFixture(t, "MODE=mine\n"+nightly)
	work := conversion{root: vdbtest.Root(t, fix.dir), opts: fix.opts, cron: crontab.Fcron, stdout: nil, stderr: nil}

	todo, err := work.plan()
	if err != nil {
		t.Fatal(err)
	}

	fix.table(t, backup+envSuffix, other, 0o600)

	err = work.write(todo)
	if !errors.Is(err, fs.ErrExist) || fix.text(t, backup+envSuffix) != other || fix.text(t, backup+".timer") != none {
		t.Errorf("write() after another file took the name = %v", err)
	}
}

func TestKeepSecretsWhenTheTableDisappears(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "MODE=mine\n"+nightly)
	fix.convert(t, cli.ExitOK)
	previous := fix.text(t, backup+envSuffix)
	work := conversion{root: vdbtest.Root(t, fix.dir), opts: fix.opts, cron: crontab.Fcron, stdout: nil, stderr: nil}

	todo, err := work.plan()
	if err != nil {
		t.Fatal(err)
	}

	err = os.Remove(filepath.Join(fix.dir, rootTable))
	if err != nil {
		t.Fatal(err)
	}

	err = work.write(todo)
	if !errors.Is(err, fs.ErrNotExist) || previous == none || fix.text(t, backup+envSuffix) != previous {
		t.Errorf("write() after the table disappeared = %v, previous environment lost", err)
	}
}

func TestPrivateCommandWithAVariableOfTheSameName(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "CRON_COMMAND=first\nCRON_COMMAND_=second\n"+nightly)
	fix.convert(t, cli.ExitOK)

	const want = "CRON_COMMAND=\"first\"\nCRON_COMMAND_=\"second\"\nCRON_COMMAND__=\"/opt/backup.sh\"\n"

	if fix.text(t, backup+envSuffix) != want ||
		!strings.Contains(fix.text(t, backup+".service"), "ExecStart=/bin/sh -c ${CRON_COMMAND__}\n") {
		t.Error("the service would run the value of a table variable as its command")
	}
}

func TestUnknownUnitDirectory(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, nightly)
	vdbtest.Link(t, fix.dir, initsys.Units, initsys.Units)
	fix.opts.pretend = true
	fix.convert(t, cli.ExitIncomplete)
}
