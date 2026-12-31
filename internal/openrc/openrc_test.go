package openrc_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	shebang = "#!/sbin/openrc-run\n"
	service = "worker"
	start   = "start"
	umask   = "umask"
	program = "/usr/bin/worker"
	command = "command=" + program + "\n"
)

// tree is a system with files, by their path, that everyone reads.
func tree(t *testing.T, files map[string]string) *fsroot.Root {
	t.Helper()

	system := portagetest.New(t)
	for file, content := range files {
		system.File(file, "")

		err := atomicfile.Write(system.Root().Host(file), []byte(content), nil)
		if err != nil {
			t.Fatal(err)
		}
	}

	return system.Root()
}

// read follows the script of the service called name in a system with files.
func read(t *testing.T, name string, files map[string]string) (*openrc.Daemon, error) {
	t.Helper()

	return openrc.Read(t.Context(), tree(t, files), name)
}

func TestReadFollowsTheScriptWithItsSettings(t *testing.T) {
	t.Parallel()

	got, err := read(t, "worker.mail", map[string]string{
		initsys.Scripts + "/worker.mail": shebang + `
description="Worker of  the queue ${RC_SVCNAME#*.}"
supervisor=supervise-daemon
command=/usr/bin/worker
command_args="--queue \"${queue:-none}\" ${extra}"
command_args_foreground="--foreground"
command_user="mail:mail"
directory=/srv/worker
output_log="/var/log/$RC_SVCNAME.log"
retry=TERM/30/KILL/5
respawn_max=0
umask=0077
depend() { need net; }
start_pre() {
	checkpath -d -m 0750 -o mail:mail /run/worker || return 1
	if [ ! -e /etc/worker.yml ]; then
		eerror "No /etc/worker.yml"
		return 1
	fi
	/usr/bin/worker check
	/usr/bin/worker index || true
}
reload() {
	ebegin "Reloading"
	supervise-daemon "$RC_SVCNAME" --signal HUP
	eend $?
}
`,
		"/etc/rc.conf":                    "rc_ulimit=\"-n 1024\"\n",
		initsys.Settings + "/worker":      "queue=shared\nexport SSD_NICELEVEL=5\nrc_ulimit=\"-n 65536 -u 100\"\n",
		initsys.Settings + "/worker.mail": "queue='two words'\nextra='--log=a$b'\nexport TOKEN=\"x\"\n",
		"/etc/worker.yml":                 "",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := &openrc.Daemon{
		Environment: map[string]string{"TOKEN": "x"}, Variables: nil,
		Options: map[string]string{
			start: start, "chdir": "/srv/worker", "stdout": "/var/log/worker.mail.log", "user": "mail:mail",
			"retry": "TERM/30/KILL/5", "respawn-max": "0", umask: "0077", "nicelevel": "5",
		},
		Description: "Worker of the queue mail", Reload: "HUP", Checks: [][]string{}, Private: "",
		Command: []string{program, "--queue", "two words", "--log=a", "--foreground"},
		Prepare: []openrc.Command{
			{Args: []string{"install", "-d", "-m", "0750", "/run/worker"}, Ignored: false},
			{Args: []string{"chown", "mail:mail", "/run/worker"}, Ignored: false},
			{Args: []string{program, "check"}, Ignored: true},
			{Args: []string{program, "index"}, Ignored: true},
		},
		Limits: [][2]string{{"-n", "65536"}, {"-u", "100"}}, Supervised: true, Forks: false,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Read() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestReadFollowsAStartOfTheScript(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + `
start() {
	ebegin "Starting"
	umask 027
	ulimit -c 0
	start-stop-daemon --start -bmp /run/worker.pid -u nobody --env MODE=quick --exec /usr/bin/worker -- -v "a b"
	eend $?
}
stop() {
	start-stop-daemon --stop --retry=60 --signal INT --pidfile /run/worker.pid
}
`,
	})
	if err != nil {
		t.Fatal(err)
	}

	want := &openrc.Daemon{
		Environment: map[string]string{"MODE": "quick"}, Variables: nil,
		Options: map[string]string{
			start: start, "background": "background", "make-pidfile": "make-pidfile", "pidfile": "/run/worker.pid",
			"user": "nobody", "exec": program, "retry": "60", "signal": "INT",
		},
		Description: "", Reload: "", Checks: nil, Private: "", Command: []string{program, "-v", "a b"},
		Prepare: nil,
		Limits:  [][2]string{{"-c", "0"}}, Supervised: false, Forks: false,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Read() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestReadTellsADaemonThatForksFromOneInTheForeground(t *testing.T) {
	t.Parallel()

	for settings, forks := range map[string]bool{
		"":                       true,
		"command_background=yes": false,
		"start_stop_daemon_args='--background --nicelevel 5'": false,
	} {
		got, err := read(t, service, map[string]string{
			initsys.Scripts + "/worker": shebang + command + "pidfile=/run/worker.pid\n" + settings + "\n",
		})
		if err != nil || got.Forks != forks || got.Supervised {
			t.Errorf("with %q, Read() = %+v, %v; want Forks %v", settings, got, err, forks)
		}
	}
}

func TestReadReloadsAfterTheChecksOfTheStart(t *testing.T) {
	t.Parallel()

	const send = "start-stop-daemon --signal HUP --pidfile /run/worker.pid\n}\n"

	for text, want := range map[string]string{
		"check() { /bin/check; }\nstart_pre() { check || return 1; }\nreload() {\ncheck || return 1\n" + send: "HUP",
		// systemd would not send the signal when a program fails that the script lets fail.
		"start_pre() { /bin/check || true; }\nreload() {\n/bin/check || true\n" + send: "",
		"reload() {\n/bin/prepare\n" + send:                                            "",
	} {
		got, err := read(t, service, map[string]string{initsys.Scripts + "/worker": shebang + command + text})
		if err != nil {
			t.Fatal(err)
		}

		if got.Reload != want || want != "" && !reflect.DeepEqual(got.Checks, [][]string{{"/bin/check"}}) {
			t.Errorf("with %q, Reload = %q after %q; want %q", text, got.Reload, got.Checks, want)
		}
	}
}

func TestReadKeepsTheDirectoryOfThePrograms(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command + "export PATH=\"/opt/bin:$PATH\"\n",
	})
	if err != nil || !reflect.DeepEqual(got.Environment, map[string]string{
		"PATH": "/opt/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}) {
		t.Errorf("Read() = %+v, %v", got, err)
	}
}

func TestReadNamesTheSettingsThatNotEveryoneReads(t *testing.T) {
	t.Parallel()

	const settings = initsys.Settings + "/worker"

	system := portagetest.New(t)
	system.File(initsys.Scripts+"/worker", shebang+command)
	system.File(settings, "queue=mail\n")

	err := os.Chmod(system.Root().Host(settings), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	got, err := openrc.Read(t.Context(), system.Root(), service)
	if err != nil || got.Private != settings {
		t.Errorf("Read() = %+v, %v", got, err)
	}
}

func TestSettingsTellWhatTheFilesGiveWithoutTheScript(t *testing.T) {
	t.Parallel()

	got, err := openrc.Settings(t.Context(), tree(t, map[string]string{
		initsys.Scripts + "/worker": shebang + "command=$(find-worker)\n",
		"/etc/rc.conf":              "unicode=YES\n",
		initsys.Settings + "/worker": "opts=\"-a $RC_SVCNAME\"\nexport TOKEN=x SSD_NICELEVEL=5\nSSD_IONICELEVEL=2:7\n" +
			"umask 027\nrc_ulimit='-n 1024'\n",
	}), service)
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(got.Environment, map[string]string{"TOKEN": "x"}) ||
		!reflect.DeepEqual(got.Options, map[string]string{"nicelevel": "5"}) ||
		!reflect.DeepEqual(got.Limits, [][2]string{{"-n", "1024"}}) || got.Variables["opts"] != "-a worker" ||
		got.Variables["unicode"] != "YES" || got.Command != nil {
		t.Errorf("Settings() = %+v", got)
	}

	_, err = openrc.Settings(t.Context(), tree(t, map[string]string{
		initsys.Settings + "/worker": "opts=$(hostname)\n",
	}), service)
	if err == nil || err.Error() != "runs hostname" {
		t.Errorf("Settings() with a program: %v", err)
	}
}

func TestReadTellsWhyItCannotFollowAScript(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		"#!/bin/sh\n" + command:               "is not one of OpenRC",
		shebang + "if\n":                      "cannot be read: ",
		shebang:                               "starts no daemon",
		shebang + command + "supervisor=s6\n": "runs s6",
		shebang + command + "start_post() { /usr/bin/true & }\n":                "runs something in the background",
		shebang + command + "start_post() { /usr/bin/true; }\n":                 "runs /usr/bin/true after its daemon",
		shebang + command + "stop_post() { rm -f /run/x; }\n":                   "runs rm to stop",
		shebang + command + "/usr/bin/true\n":                                   "runs /usr/bin/true to set its variables",
		shebang + command + "export HOME=$(home-of worker)\n":                   "runs home-of",
		shebang + command + "command_args=$(/bin/args)\n":                       "reads what /bin/args tells",
		shebang + command + "start_pre() { echo x >/run/x; }\n":                 "writes /run/x",
		shebang + command + "start_pre() { grep -q x /etc/x; }\n":               "runs grep",
		shebang + command + "start_pre() { ulimit -a; }\n":                      "runs ulimit -a",
		shebang + command + "capabilities=x\n":                                  "runs start-stop-daemon with --capabilities",
		shebang + command + "start_pre() { eend 1 'No queue'; }\n":              "fails: No queue",
		shebang + command + "start_pre() { return 1; }\n":                       "fails: exit status 1",
		shebang + command + "start_pre() { checkpath -W /x; }\n":                "runs checkpath with -W",
		shebang + command + "start_pre() { checkpath -d; }\n":                   "gives no path to checkpath",
		shebang + "start() { start-stop-daemon --stop --exec /bin/x; }\n":       "starts no daemon",
		shebang + command + "start_pre() { /bin/try || command=/bin/other; }\n": "depends on what /bin/try returns",
	} {
		got, err := read(t, service, map[string]string{initsys.Scripts + "/worker": script})
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("Read(%q) = %+v, %v; want %q", script, got, err, want)
		}
	}
}

func TestReadLeavesAScriptThatDoesNotEnd(t *testing.T) {
	t.Parallel()

	system := portagetest.New(t)
	system.File(initsys.Scripts+"/worker", shebang+command+"start_pre() { while :; do :; done; }\n")

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	_, err := openrc.Read(ctx, system.Root(), service)
	if err == nil || err.Error() != "does not end by itself" {
		t.Errorf("Read() = %v", err)
	}
}

func TestReadChangesNothing(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := filepath.Join(dir, "made")

	_, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command + "start_pre() { /usr/bin/touch " + target + "; mkdir " + target +
			"; }\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = os.Lstat(target)
	if err == nil {
		t.Error("Read() ran a program of the script")
	}
}

// A real one: media-sound/mt-daapd compares variables that it did not set.
func TestReadRefusesATestThatTheInterpreterCannotTell(t *testing.T) {
	t.Parallel()

	_, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command + "if [ -n ${INSTANCE} -a ${NAME} != worker ]; then :; fi\n",
	})
	if err == nil {
		t.Error("Read() took a test that the shell refuses")
	}
}

func TestReadLoadsTheModulesThatTheScriptLoads(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command +
			"start_pre() { [ -d /sys/module/8021q ] || modprobe 8021q || return 1; }\n",
		"/sys/module/8021q/refcnt": "0\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(got.Prepare, []openrc.Command{{Args: []string{"modprobe", "8021q"}, Ignored: false}}) {
		t.Errorf("Read() prepares %+v; want modprobe 8021q", got.Prepare)
	}
}

func TestReadDoesNotKeepTheFilesOfToday(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command +
			"start_pre() { rm -f /var/lib/worker/*.lock; chown worker /var/log/worker/*.log; }\n",
		"/var/lib/worker/20261228.lock": "",
		"/var/log/worker/20261228.log":  "",
	})
	if err != nil {
		return
	}

	for _, item := range got.Prepare {
		if strings.Contains(strings.Join(item.Args, " "), "20261228") {
			t.Errorf("Read() prepares %q, with the files of today", item.Args)
		}
	}
}

func TestReadTakesTheSettingsOfTheRunlevel(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker":          shebang + command + "command_args=$opts\n",
		initsys.Settings + "/worker":         "opts=--slow\n",
		initsys.Settings + "/worker.default": "opts=--quick\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(got.Command, []string{program, "--quick"}) {
		t.Errorf("Read() starts %q; want --quick", got.Command)
	}
}

// As net-analyzer/zabbix does in zabbix-jmx-proxy.
func TestReadKeepsTheDirectoryOfTheScript(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + "start() {\ncd /opt/worker\n" +
			"start-stop-daemon --start -bmp /run/worker.pid --exec /usr/bin/java -- -cp lib Worker\n}\n",
		"/opt/worker/lib/worker.jar": "",
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.Options["chdir"] != "/opt/worker" {
		t.Errorf("Read() starts the daemon in %q; want /opt/worker", got.Options["chdir"])
	}
}

func TestReadKeepsTheVariablesOfTheCall(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"start() { MODE=quick start-stop-daemon --start --exec /usr/bin/worker; }\n",
		"start() { local MODE=quick; export MODE; start-stop-daemon --start --exec /usr/bin/worker; }\n",
		"start() { ( export MODE=quick; start-stop-daemon --start --exec /usr/bin/worker ); }\n",
		"start() { MODE=quick default_start; }\n",
	} {
		got, err := read(t, service, map[string]string{initsys.Scripts + "/worker": shebang + command + text})
		if err != nil {
			t.Fatal(err)
		}

		if got.Environment["MODE"] != "quick" {
			t.Errorf("with %q, Environment = %v; want MODE=quick", text, got.Environment)
		}
	}
}

// As net-vpn/openconnect does with the password of its settings.
func TestReadRefusesADaemonThatReadsFromTheScript(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"start() { default_start <<EOF\n${password}\nEOF\n}\n",
		"start() { default_start </etc/worker.password; }\n",
		"start() { echo \"${password}\" | default_start; }\n",
		"start_pre() { echo \"${password}\" | /usr/bin/worker login; }\n",
	} {
		got, err := read(t, service, map[string]string{
			initsys.Scripts + "/worker":  shebang + command + text,
			initsys.Settings + "/worker": "password=x\n",
			"/etc/worker.password":       "x\n",
		})
		if err == nil {
			t.Errorf("Read(%q) = %+v; want an error", text, got)
		}
	}
}

func TestReadLeavesTheUmaskOfTheShellOutOfTheDaemon(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command + "start_pre() { umask 077; checkpath -d /run/worker; }\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.Options["umask"] != "" {
		t.Errorf("Read() gives the daemon the umask %s; start-stop-daemon gives it 022", got.Options["umask"])
	}

	// The command gets that umask, and the daemon does not: a unit has one for both.
	got, err = read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command + "start_pre() { umask 077; /usr/bin/worker keys; }\n",
	})
	if err == nil {
		t.Errorf("Read() = %+v; want an error", got)
	}
}

// The umask of a step is not that of the next one.
func TestReadStartsEachStepWithTheUmaskOfTheSettings(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang + command + "check() { /usr/bin/worker -t || return 1; }\n" +
			"start_pre() { check || return 1; umask 077; }\n" +
			"reload() { check && start-stop-daemon --signal HUP --exec /usr/bin/worker; }\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Prepare) != 1 || !reflect.DeepEqual(got.Checks, [][]string{{program, "-t"}}) {
		t.Errorf("Read() = %+v; want a command before the daemon and another one before its signal", got)
	}
}

func TestStartAsWinsOverExecInStartStopDaemon(t *testing.T) {
	t.Parallel()

	got, err := read(t, service, map[string]string{
		initsys.Scripts + "/worker": shebang +
			"start() { start-stop-daemon --start --exec /usr/bin/python3 --startas /usr/sbin/mydaemon; }\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(got.Command, []string{"/usr/sbin/mydaemon"}) {
		t.Fatalf("Command = %q; want [/usr/sbin/mydaemon]", got.Command)
	}
}
