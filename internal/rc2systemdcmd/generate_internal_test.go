package rc2systemdcmd

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/internal/openrc"
	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	retryOption = "retry"

	runScript  = "#!/sbin/openrc-run\n"
	workerUnit = initsys.Units + "/worker.service"
	workerEnv  = workerUnit + envSuffix
)

// worker adds to the fixture a service of no package, with a script that glus can follow.
func (f *fixture) worker(t *testing.T) {
	t.Helper()

	f.tree.File(initsys.Scripts+"/worker", runScript+"supervisor=supervise-daemon\ncommand=/usr/bin/worker\n"+
		"command_args=\"--rate 50% '--note=a \\\"b\\\"'\"\ncommand_user=mail:mail\nrespawn_delay=5\nretry=INT/30/KILL/5\n"+
		"export TOKEN=secret\nstart_pre() { checkpath -d -m 0700 -o mail:mail /run/worker; }\n")
	f.tree.File(openRCTree, "depinfo_1_service='worker'\ndepinfo_1_ineed_0='net'\ndepinfo_1_ineed_1='localmount'\n"+
		"depinfo_1_iuse_0='logger'\ndepinfo_1_iuse_1='tunnel'\ndepinfo_1_iafter_0='upsd'\ndepinfo_1_ibefore_0='bridge'\n"+
		"depinfo_2_service='sshd'\ndepinfo_2_iprovide_0='tunnel'\n"+
		"depinfo_3_service='bridge'\ndepinfo_3_ineed_0='broker'\ndepinfo_3_iafter_0='worker'\n")
	f.start(t, "default", "worker")
}

func TestAServiceWithoutUnitGetsOneFromItsScript(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.worker(t)

	const want = `# Written by glus rc2systemd, from /etc/init.d/worker. Without this line, glus leaves the file as it is.
[Unit]
Description=worker
Wants=network-online.target sshd.service
After=network-online.target sshd.service nut.target
StartLimitIntervalSec=12
StartLimitBurst=11

[Service]
Type=exec
User=mail
Group=mail
ExecStartPre=+install -d -m 0700 /run/worker
ExecStartPre=+chown mail:mail /run/worker
ExecStart=/usr/bin/worker --rate 50%% "--note=a \"b\""
Restart=always
RestartSec=5
KillSignal=SIGINT
TimeoutStopSec=30
Environment="TOKEN=secret"

[Install]
WantedBy=multi-user.target
`

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stderr != "" || strings.Contains(stdout, "secret") ||
		!strings.Contains(stdout, "\n    | Environment=\"TOKEN=…\n") ||
		!strings.Contains(stdout, "\n  worker: worker.service, which glus writes from its script\n") {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	// It names the unit of upsd, which came with the update.
	if got := fix.read(t, workerUnit); got != want {
		t.Errorf("the unit holds\n%s\nwant\n%s", got, want)
	}

	target, err := fix.tree.Root().Readlink(wants + "worker.service")
	if err != nil || target != workerUnit {
		t.Errorf("the unit is enabled by a link to %q, %v", target, err)
	}
}

func TestAUnitOfGlusFollowsItsScriptUntilItIsEdited(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.worker(t)
	fix.run(t)

	fix.tree.File(initsys.Settings+"/worker", "command_user=daemon\n")
	fix.tree.File(initsys.Scripts+"/worker", runScript+"command=/usr/bin/worker\ncommand_background=yes\n")
	fix.run(t)

	got := fix.read(t, workerUnit)
	if !strings.Contains(got, "\nUser=daemon\n") || strings.Contains(got, "Restart=") {
		t.Fatalf("the unit does not follow its script:\n%s", got)
	}

	// What cannot be followed any more leaves the unit that glus wrote.
	fix.tree.File(initsys.Scripts+"/worker", runScript+"command=$(find-worker)\n")

	status, stdout, _ := fix.run(t)
	if status != cli.ExitOK || fix.read(t, workerUnit) != got {
		t.Errorf("run() with another script = %d, stdout\n%s", status, stdout)
	}

	const own = "[Service]\nExecStart=/bin/true\n"

	fix.tree.File(initsys.Scripts+"/worker", runScript+"command=/usr/bin/worker\n")
	fix.tree.File(workerUnit, own)
	fix.run(t)

	if got := fix.read(t, workerUnit); got != own {
		t.Errorf("the unit of the user holds\n%s", got)
	}
}

func TestVariablesThatNotEveryoneReadsStayOutOfTheUnit(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.worker(t)
	fix.tree.File(initsys.Settings+"/worker", "export TOKEN='a\"$b'\n")
	fix.tree.File(initsys.Scripts+"/worker", runScript+"command=/usr/bin/worker\n")

	root := fix.tree.Root()

	err := os.Chmod(root.Host(initsys.Settings+"/worker"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stderr != "" || strings.Contains(stdout, "a\"") ||
		!strings.Contains(stdout, "\n    | TOKEN=…\n") {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	info, err := root.Stat(workerEnv)
	if err != nil || info.Mode().Perm() != 0o600 || fix.read(t, workerEnv) != "TOKEN=\"a\\\"\\$b\"\n" {
		t.Errorf("%s holds %q, %v, %v", workerEnv, fix.read(t, workerEnv), info, err)
	}

	unit := fix.read(t, workerUnit)
	if !strings.Contains(unit, "\nEnvironmentFile="+workerEnv+"\n") || strings.Contains(unit, "TOKEN") {
		t.Errorf("the unit holds\n%s", unit)
	}
}

func TestAMaskedUnitIsNotWritten(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.worker(t)
	vdbtest.Link(t, fix.tree.Dir, workerUnit, unitfile.Masked)

	status, stdout, _ := fix.run(t)
	if status != migration.ExitBlocked || !strings.Contains(stdout, "; its script has the name of a masked unit\n") {
		t.Errorf("run() = %d, stdout\n%s", status, stdout)
	}
}

func TestDaemonLines(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		options map[string]string
		want    string
		limits  [][2]string
	}{
		"forks": {
			options: map[string]string{"pidfile": "/run/worker.pid", retryOption: "60"}, limits: nil,
			want: "Type=forking\nPIDFile=/run/worker.pid\nSetLoginEnvironment=yes\nExecStart=/bin/x\nTimeoutStopSec=60",
		},
		"priorities": {
			options: map[string]string{"nicelevel": "-5", "ionice": "2:7", "oom-score-adj": "100", "no-new-privs": "y"},
			limits:  [][2]string{{"-l", "64"}, {"-n", "1024"}, {"-c", "unlimited"}},
			want: "Type=forking\nNice=-5\nOOMScoreAdjust=100\nIOSchedulingClass=2\nIOSchedulingPriority=7\n" +
				"LimitMEMLOCK=64K\nLimitNOFILE=1024\nLimitCORE=infinity\nNoNewPrivileges=yes\nSetLoginEnvironment=yes\n" +
				"ExecStart=/bin/x",
		},
		"files": {
			options: map[string]string{
				"chdir": "/srv/%x", "stdin": "/in", "stdout": "/out", "stderr": "/err", "notify": "socket:ready",
				"signal": "SIGQUIT",
			},
			limits: nil,
			want: "Type=notify\nSetLoginEnvironment=yes\nWorkingDirectory=/srv/%%x\nStandardInput=file:/in\n" +
				"StandardOutput=append:/out\n" +
				"StandardError=append:/err\nExecStart=/bin/x\nKillSignal=SIGQUIT",
		},
		"stops without a limit": {
			options: map[string]string{retryOption: "SIGTERM/forever"}, limits: nil,
			want: "Type=forking\nSetLoginEnvironment=yes\nExecStart=/bin/x\nTimeoutStopSec=infinity",
		},
	} {
		lines, err := daemonLines(&openrc.Daemon{
			Environment: nil, Variables: nil,
			Options:     test.options,
			Description: "",
			Reload:      "",
			Checks:      nil,
			Private:     "",
			Command:     []string{"/bin/x"},
			Prepare:     nil,
			Limits:      test.limits,
			Supervised:  false,
			Forks:       true,
		})
		if got := strings.Join(lines, "\n"); err != nil || got != test.want {
			t.Errorf("%s: daemonLines() =\n%s\n%v; want\n%s", name, got, err, test.want)
		}
	}
}

func TestAUnitCannotDoWhatSomeOptionsDo(t *testing.T) {
	t.Parallel()

	for option, value := range map[string]string{"chroot": "/srv", "umask": "u=rwx", "notify": "fd:3"} {
		_, err := daemonLines(&openrc.Daemon{
			Environment: nil,
			Variables:   nil,
			Options:     map[string]string{option: value},
			Description: "",
			Reload:      "",
			Checks:      nil,
			Private:     "",
			Command:     []string{"/bin/x"},
			Prepare:     nil,
			Limits:      nil,
			Supervised:  true,
			Forks:       false,
		})
		if err == nil {
			t.Errorf("daemonLines() takes --%s %s", option, value)
		}
	}

	_, err := limitLines([][2]string{{"-c", "100"}})
	if err == nil {
		t.Error("limitLines() takes a size of core in blocks")
	}
}

// A signal may be a number, which systemd reads without SIG, and "-9" is SIGKILL and not a time.
func TestTheSignalsMayBeNumbers(t *testing.T) {
	t.Parallel()

	for retry, want := range map[string]string{
		"3": "TimeoutStopSec=3", "-3/30/-9/5": "KillSignal=3 TimeoutStopSec=30",
		"SIGQUIT/30/KILL/5": "KillSignal=SIGQUIT TimeoutStopSec=30",
	} {
		if got := strings.Join(stopLines(map[string]string{retryOption: retry}), " "); got != want {
			t.Errorf("stopLines(%s) = %s; want %s", retry, got, want)
		}
	}

	if got := stopLines(map[string]string{"signal": "3"}); !slices.Equal(got, []string{"KillSignal=3"}) {
		t.Errorf("stopLines() of the signal 3 = %q", got)
	}
}

// OpenRC runs reload as root, as what goes before the daemon: the test of the settings may read a key.
func TestTheChecksOfAReloadRunAsRoot(t *testing.T) {
	t.Parallel()

	check := []string{"/usr/bin/worker", "-t"}

	lines, err := daemonLines(&openrc.Daemon{
		Environment: nil, Variables: nil, Options: map[string]string{"user": "worker"}, Description: "",
		Reload: "HUP", Checks: [][]string{check}, Private: "", Command: check[:1],
		Prepare: []openrc.Command{{Args: check, Ignored: false}}, Limits: nil, Supervised: false, Forks: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"ExecStartPre=+/usr/bin/worker -t", "ExecReload=+/usr/bin/worker -t"} {
		if !slices.Contains(lines, want) {
			t.Errorf("the unit lacks %s:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

func TestStopLinesKeepsNineSecondTimeoutBeforeLaterSignal(t *testing.T) {
	t.Parallel()

	got := stopLines(map[string]string{"retry": "TERM/9/INT/10/KILL/5"})
	if !slices.Equal(got, []string{"TimeoutStopSec=19"}) {
		t.Fatalf("stopLines(TERM/9/INT/10/KILL/5) = %q; want [TimeoutStopSec=19]", got)
	}
}

func TestPlanRedactsMultilineEnvValues(t *testing.T) {
	t.Parallel()

	item := setting{
		name:    "/etc/systemd/system/worker.service.env",
		content: "SECRET=\"line1\nsecret-line2\"\n",
		from:    "test",
		target:  "",
		like:    "",
	}
	planned := &plan{
		profile: profileChange{from: "", to: "", link: "", target: ""},
		rebuilt: nil, settings: []setting{item}, services: nil,
		blockers: nil, notes: nil, awaited: nil, links: nil,
	}

	got := strings.Join(planned.settingLines(), "\n")
	if strings.Contains(got, "secret-line2") {
		t.Fatalf("settingLines leaked multiline secret:\n%s", got)
	}
}
