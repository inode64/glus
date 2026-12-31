package rc2systemdcmd

import (
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestGo2RTCUsesTheNameOfItsConfiguration(t *testing.T) {
	t.Parallel()

	const template = unitsDir + "go2rtc@.service"

	fix := newFixture(t)
	fix.install(t, "media-video/go2rtc-1.9", "", initsys.Scripts+"/go2rtc", template, "/usr/bin/go2rtc")
	fix.tree.File(template, "[Unit]\nDescription=Camera %I\n[Service]\n"+
		"ExecStart=/usr/bin/go2rtc -config /etc/go2rtc/%i.yaml\n[Install]\nWantedBy=multi-user.target\n")
	fix.tree.File("/etc/go2rtc/go2rtc.yaml", "streams: {}\n")
	fix.tree.File("/etc/go2rtc/front-door.yaml", "streams: {}\n")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/go2rtc.front-door", "go2rtc")
	fix.start(t, "default", "go2rtc", "go2rtc.front-door")

	status, stdout, stderr := fix.run(t)
	if status != 0 || stderr != "" {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	for _, name := range []string{"go2rtc@go2rtc.service", "go2rtc@front-door.service"} {
		target, err := fix.tree.Root().Readlink(wants + name)
		if err != nil || target != template {
			t.Errorf("%s leads to %q, %v; want %q", name, target, err, template)
		}
	}
}

func TestSambaGetsTheUnitsOfItsDaemons(t *testing.T) {
	t.Parallel()

	units := []string{"samba.service", "smb.service", "nmb.service", "winbind.service"}

	for name, test := range map[string]struct {
		settings string
		want     []string
	}{
		"samba":         {"daemon_list=\"smbd nmbd\"\n", units[1:3]},
		"samba.winbind": {"daemon_list=\"smbd nmbd\"\n", units[3:]},
		"samba ":        {"daemon_list=samba4\n", units[:1]},
		"samba  ":       {"daemon_list=\"smbd ctdbd\"\n", nil},
	} {
		service := strings.TrimSpace(name)
		fix := newFixture(t)
		fix.install(t, "net-fs/samba-4.22", "", initsys.Scripts+"/samba", unitsDir+units[0], unitsDir+units[1],
			unitsDir+units[2], unitsDir+units[3])
		fix.tree.File(initsys.Settings+"/samba", test.settings)
		fix.start(t, "default", service)

		if service != samba {
			vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/"+service, samba)
		}

		status, stdout, _ := fix.run(t)
		if (status == migration.ExitBlocked) != (test.want == nil) {
			t.Errorf("with %q, run() = %d, stdout\n%s", test.settings, status, stdout)
		}

		for _, used := range units {
			_, err := fix.tree.Root().Readlink(wants + used)
			if (err == nil) != slices.Contains(test.want, used) {
				t.Errorf("%s with %q: the link of %s: %v", service, test.settings, used, err)
			}
		}
	}
}

func TestAUnitWithoutItsProgramGivesWayToTheScript(t *testing.T) {
	t.Parallel()

	const (
		program = "/usr/libexec/worker-start"
		dropIn  = initsys.Units + "/worker.service.d/start.conf"
	)

	for name, test := range map[string]struct {
		line string
		// file is one more file of the system, with its text.
		file, text string
		replaced   bool
	}{
		"missing":             {"ExecStart=" + program + " -d", "", "", true},
		"missing, as root":    {"ExecStart=+" + program, "", "", true},
		"there":               {"ExecStart=" + program, program, "#!/bin/sh\n", false},
		"not needed":          {"ExecStart=-" + program, "", "", false},
		"found by its name":   {"ExecStart=worker", "", "", false},
		"told by an instance": {"ExecStart=/usr/libexec/%i", "", "", false},
		"given by a drop-in":  {"ExecStart=" + program, dropIn, "[Service]\nExecStart=\nExecStart=worker\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fix := newFixture(t)
			fix.worker(t)
			fix.tree.File(unitsDir+"worker.service", "[Service]\n"+test.line+"\n"+wantedBy)

			if test.file != "" {
				fix.tree.File(test.file, test.text)
			}

			status, stdout, _ := fix.run(t)
			got := fix.read(t, workerUnit)

			if status != 0 || test.replaced != strings.Contains(got, "ExecStart=/usr/bin/worker") {
				t.Errorf("run() = %d, stdout\n%s\nthe unit of glus holds\n%s", status, stdout, got)
			}
		})
	}
}

func TestAUnitWithoutItsProgramIsInTheWay(t *testing.T) {
	t.Parallel()

	const line = "[Service]\nExecStart=/usr/libexec/worker-start\n" + wantedBy

	fix := newFixture(t)
	fix.worker(t)
	fix.tree.File(initsys.Scripts+"/worker", runScript+"start() { /bin/worker & }\n")
	fix.tree.File(unitsDir+"worker.service", line)

	status, stdout, _ := fix.run(t)
	if status != migration.ExitBlocked ||
		!strings.Contains(stdout, "worker: worker.service starts /usr/libexec/worker-start, which is missing; its") {
		t.Errorf("run() = %d, stdout\n%s", status, stdout)
	}

	// What the administrator wrote stays.
	fix.tree.File(workerUnit, line)

	status, stdout, _ = fix.run(t)
	if got := fix.read(t, workerUnit); status != 0 || got != line {
		t.Errorf("run() = %d, stdout\n%s\nthe unit holds\n%s", status, stdout, got)
	}
}

func TestUnitNamesOfInstances(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, script string
		want         [][]string
	}{
		{"php8.4", "php-fpm", [][]string{{"php8.4.service"}, {"php-fpm@8.4.service"}}},
		{"php8.4_shop", "php-fpm", [][]string{{"php8.4_shop.service"}}},
		{
			"upsdrv.office", "upsdrv",
			[][]string{
				{nutTarget, "nut-driver.target", "nut-driver-enumerator.service"},
				{"upsdrv.office.service"},
				{"upsdrv@office.service"},
			},
		},
	} {
		got := unitNames(newFixture(t).tree.Root(), test.name, test.script)
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("unitNames(%s) = %q; want %q", test.name, got, test.want)
		}
	}
}

// phpScript does what the script of PHP-FPM does, changed so that a pool of its own runs the program of its version.
const phpScript = `#!/sbin/openrc-run
PHP_SLOT="${SVCNAME#php-fpm-}"
PHP_FPM_CONF="/etc/php/fpm-${PHP_SLOT}/php-fpm.conf"
command="/usr/lib64/${PHP_SLOT%%[_-]*}/bin/php-fpm"
pidfile="/run/php-fpm-${PHP_SLOT}.pid"
command_args="--fpm-config ${PHP_FPM_CONF} --pid ${pidfile} --daemonize"
start_stop_daemon_args="--wait 5000 ${PHP_FPM_UMASK:+--umask ${PHP_FPM_UMASK}}"
configtest() {
	OUTPUT=$( ${command} ${command_args} --test 2>&1 )
	local exit_code=$?
	[ $exit_code -ne 0 ] && echo "${OUTPUT}" >&2
	eend $exit_code
}
start_pre() {
	if [ "${RC_CMD}" != "restart" ] ; then
		configtest || return $?
	fi
	service_set_value PHP_SLOT "${PHP_SLOT}"
}
reload() {
	configtest || return $?
	start-stop-daemon --signal USR2 --pidfile "${pidfile}"
	eend $?
}
`

func TestAPoolOfPHPGetsAUnit(t *testing.T) {
	t.Parallel()

	const (
		pool = "php8.4_shop"
		args = "/usr/lib64/php8.4/bin/php-fpm --fpm-config /etc/php/fpm-php8.4_shop/php-fpm.conf " +
			"--pid /run/php-fpm-php8.4_shop.pid --daemonize"
	)

	fix := newFixture(t)
	fix.install(t, "app-eselect/eselect-php-0.9.10", "", initsys.Scripts+"/php-fpm")
	fix.tree.File(initsys.Scripts+"/php-fpm", phpScript)
	fix.install(t, "dev-lang/php-8.4.1", "systemd")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/"+pool, phpFPM)
	fix.start(t, "default", pool)
	fix.tree.File(initsys.Settings+"/"+pool, "PHP_FPM_UMASK=007\n")

	status, stdout, _ := fix.run(t)
	got := fix.read(t, initsys.Units+"/"+pool+".service")

	for _, want := range []string{
		"Type=forking\nPIDFile=/run/php-fpm-php8.4_shop.pid\n", "UMask=007\n", "ExecStartPre=" + args + " --test\n",
		"ExecStart=" + args + "\n", "ExecReload=" + args + " --test\nExecReload=/bin/kill -USR2 $MAINPID\n",
	} {
		if status != 0 || !strings.Contains(got, want) {
			t.Errorf("run() = %d, stdout\n%s\nthe unit holds\n%s\nwithout\n%s", status, stdout, got, want)
		}
	}
}

func TestDCCStartsItsInterfaceWithItsSettings(t *testing.T) {
	t.Parallel()

	for settings, blocked := range map[string]bool{
		"DCC_LIBEXEC=/usr/sbin\nDCCIFD_ENABLE='on' # interface\n":                  false,
		"DCC_LIBEXEC=/usr/sbin\nDCCIFD_ENABLE='on'\nDCCM_ENABLE=\"on\" # filter\n": true,
		"DCC_LIBEXEC=/usr/sbin\nDCCD_ENABLE=off\nDCCIFD_ENABLE=on\n":               false,
		"DCC_LIBEXEC=/usr/sbin\nDCCD_ENABLE=on\nDCCIFD_ENABLE=on\n":                true,
		"DCC_LIBEXEC=/usr/sbin\nDCCIFD_ENABLE=off\n":                               true,
		"DCC_LIBEXEC=/var/dcc/libexec\nDCCD_ENABLE=off\nDCCIFD_ENABLE=on\n":        true,
		"DCC_LIBEXEC=/usr/sbin\nDCCM_ENABLE=on\nGREY_ENABLE=\nDCCIFD_ENABLE=on":    true,
	} {
		fix := newFixture(t)
		fix.install(t, "mail-filter/dcc-2.3", "", initsys.Scripts+"/dcc", unitsDir+"dccifd.service")
		fix.start(t, "default", "dcc")
		fix.tree.File("/usr/sbin/start-dccifd", "")
		fix.tree.File(dccSettings, settings)

		status, stdout, _ := fix.run(t)
		if blocked != (status == migration.ExitBlocked) {
			t.Errorf("with %q, run() = %d, stdout\n%s", settings, status, stdout)
		}

		got := fix.read(t, initsys.Units+"/dccifd.service.d/"+ownDropIn)
		if !blocked && !strings.HasSuffix(got, "[Service]\nEnvironment=USER=root\nExecStart=\n"+
			"ExecStart=/usr/sbin/start-dccifd\n") {
			t.Errorf("the drop-in holds\n%s", got)
		}
	}
}

// tunnel installs OpenVPN, with a service called name in a runlevel and its configuration.
func (f *fixture) tunnel(t *testing.T, name, configuration string) {
	t.Helper()

	const script = initsys.Scripts + "/openvpn"

	f.install(t, "net-vpn/openvpn-2.7", "", script, unitsDir+"openvpn-client@.service",
		unitsDir+"openvpn-server@.service")

	sum, err := pkgdb.MD5(f.tree.Root(), script)
	if err != nil {
		t.Fatal(err)
	}

	f.tree.File(path.Join(vdb.DatabaseDir, "net-vpn/openvpn-2.7", "CONTENTS"), "obj "+script+" "+sum+" 1\n")
	vdbtest.Link(t, f.tree.Dir, initsys.Scripts+"/openvpn."+name, "openvpn")
	f.start(t, "default", "openvpn."+name)
	f.tree.File("/etc/openvpn/"+name+".conf", configuration)

	for _, role := range []string{"client", "server"} {
		f.tree.File(unitsDir+"openvpn-"+role+"@.service", "[Service]\nType=notify\nWorkingDirectory=/etc/openvpn/"+role+
			"\nExecStart=/usr/sbin/openvpn --config %i.conf\n[Install]\nWantedBy=multi-user.target\n")
	}
}

func TestOpenVPNStartsWithTheArgumentsOfOpenRC(t *testing.T) {
	t.Parallel()

	const server = "openvpn-server@office.service"

	const hooks = " --up-delay --up-restart --script-security 2 --up /etc/openvpn/up.sh --down-pre" +
		" --down /etc/openvpn/down.sh"

	for name, test := range map[string]struct {
		configuration, settings, unit, directory, arguments string
	}{
		"a client": {
			"client\n  remote vpn.example 1194\n<auth-user-pass>\nuser\ndaemon\n</auth-user-pass>\n", "PEER_DNS=yes\n",
			"openvpn-client@office.service", vpnDir, " --cd /etc/openvpn" + hooks + " --setenv PEER_DNS yes",
		},
		"a server": {
			"# remote\nmode server\nuser nobody\n", "", server, vpnDir,
			" --cd /etc/openvpn --group openvpn",
		},
		"a peer that waits": {
			"remote vpn.example\ncd /srv/vpn\n", "DETECT_CLIENT=no\n", server, vpnDir,
			" --user openvpn --group openvpn",
		},
		"another directory": {
			"", "VPNDIR=/srv/vpn\n", server, "/srv/vpn",
			" --cd /srv/vpn --user openvpn --group openvpn",
		},
	} {
		fix := newFixture(t)
		fix.tunnel(t, "office", test.configuration)
		fix.tree.File("/srv/vpn/office.conf", test.configuration)
		fix.tree.File(initsys.Settings+"/openvpn", test.settings)

		status, stdout, stderr := fix.run(t)
		if status != 0 || stderr != "" || strings.Contains(stdout, "conf.d/openvpn (") {
			t.Fatalf("with %s, run() = %d, stderr %q, stdout\n%s", name, status, stderr, stdout)
		}

		want := "[Service]\nWorkingDirectory=" + test.directory + "\nExecStart=\nExecStart=/usr/sbin/openvpn " +
			"--suppress-timestamps --config " + test.directory + "/office.conf" + test.arguments + "\n"

		if got := fix.read(t, initsys.Units+"/"+test.unit+".d/"+ownDropIn); !strings.HasSuffix(got, "\n"+want) {
			t.Errorf("with %s, the drop-in holds\n%s\nwithout\n%s", name, got, want)
		}

		_, err := fix.tree.Root().Readlink(wants + test.unit)
		if err != nil {
			t.Errorf("with %s, its unit is not enabled: %v", name, err)
		}
	}
}

func TestOpenVPNStaysBlockedWhenTheUnitCannotDoAsOpenRC(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ file, content, want string }{
		{"/etc/openvpn/openvpn.office-up.sh", "", "runs /etc/openvpn/openvpn.office-up.sh"},
		{"/etc/openvpn/office.conf", "remote a\ndaemon\n", "which has the option daemon, config or inetd"},
		{"/etc/openvpn/office.conf", "remote a\nkey /root/vpn.key\n", "reads files of a home, which the unit hides"},
		{initsys.Scripts + "/openvpn", "#!/sbin/openrc-run\n:\n", "is not as its package installed it"},
		{initsys.Settings + "/openvpn", "PEER_DNS=$(hostname)\n", "one of them runs hostname"},
		{initsys.Settings + "/openvpn", "VPNDIR=/srv/none\n", "reads /srv/none/office.conf, which glus cannot"},
	} {
		fix := newFixture(t)
		fix.tunnel(t, "office", "remote a\n")
		fix.tree.File(test.file, test.content)
		before := fix.snapshot(t)

		status, stdout, _ := fix.run(t)
		if status != migration.ExitBlocked || !strings.Contains(stdout, " does not do as OpenRC: its script ") ||
			!strings.Contains(stdout, test.want+"\n") || fix.snapshot(t) != before {
			t.Errorf("with %s, run() = %d, without %q in\n%s", test.file, status, test.want, stdout)
		}
	}

	// The user may still choose the unit, for a configuration where it expects it.
	fix := newFixture(t)
	fix.tunnel(t, "office", "remote a\ndaemon\n")
	fix.opts.units["openvpn.office"] = []string{"openvpn-client@office.service"}

	status, stdout, _ := fix.run(t)
	if status != 0 || fix.read(t, initsys.Units+"/openvpn-client@office.service.d/"+ownDropIn) != "" {
		t.Errorf("run() with --unit = %d, stdout\n%s", status, stdout)
	}
}

// TestServiceOfAJobIsNoDaemon does not take the service that glus cron2systemd wrote for a job of the same name for the
// unit of a service of OpenRC.
func TestServiceOfAJobIsNoDaemon(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File(initsys.Scripts+"/intranet", "#!/sbin/openrc-run\nstart() { /opt/intranet/daemon & }\n")
	fix.start(t, "default", "intranet")
	fix.tree.File(initsys.Units+"/intranet.service", crontab.Written+" from /etc/cron.d/intranet:1 of cronie\n"+
		"[Service]\nType=oneshot\nExecStart=/bin/sh -c /opt/intranet/clean\n")

	fix.opts.pretend = true

	_, stdout, _ := fix.run(t)
	if !strings.Contains(stdout, "\n  intranet: intranet.service runs a job of cron") {
		t.Errorf("run() =\n%s", stdout)
	}
}

// The script of OpenRC takes for a client a configuration with "remote" on any line, also inside <connection>.
func TestAClientWithConnectionsIsAClient(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tunnel(t, "branch", "client\ndev tun\n<connection>\nremote vpn1.example 1194 udp\n</connection>\n"+
		"<connection>\nremote vpn2.example 443 tcp\n</connection>\n<ca>\ncd x\n</ca>\nuser nobody\n")

	status, stdout, stderr := fix.run(t)
	if !strings.Contains(stdout, "openvpn.branch: openvpn-client@branch.service") {
		t.Errorf("status %d, and the tunnel is no client\n%s\n%s", status, stdout, stderr)
	}

	got := openVPNOptions("<connection>\nremote a\n</connection>\n<ca>\ncd x\n</ca>\nuser nobody\n")
	if !got["remote"] || got["cd"] || !got["user"] {
		t.Errorf("openVPNOptions() = %v", got)
	}
}

func TestTakeOpenVPNUsesOpenRCYesNoForDetectClient(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tunnel(t, "branch", "dev tun\nremote vpn.example 1194\n")
	fix.tree.File("/etc/conf.d/openvpn.branch", "DETECT_CLIENT=\"YES\"\n")

	status, stdout, stderr := fix.run(t)
	if !strings.Contains(stdout, "openvpn.branch: openvpn-client@branch.service") {
		t.Fatalf("status %d, DETECT_CLIENT=YES did not pick client unit:\n%s\n%s", status, stdout, stderr)
	}
}

func TestTakeDCCHandlesQuotedSettings(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File("/usr/lib/systemd/system/dccifd.service", "[Service]\nExecStart=/usr/libexec/dcc/dccifd\n")
	fix.tree.File("/usr/libexec/dcc/start-dccifd", "#!/bin/sh\n")
	fix.tree.File(dccSettings, "DCC_LIBEXEC=/usr/libexec/dcc\nDCCIFD_ENABLE=on\nDCCM_ENABLE=\"on\"\n")

	var item service

	item.name = dcc

	var sys system

	sys.root, sys.opts = fix.tree.Root(), fix.opts

	if sys.takeDCC(&item) {
		t.Fatalf("takeDCC enabled dccifd despite quoted DCCM_ENABLE=\"on\": %+v", item)
	}

	fix.tree.File(dccSettings, "DCC_LIBEXEC=\"/usr/libexec/dcc\"\nDCCIFD_ENABLE=\"on\"\n")

	if !sys.takeDCC(&item) {
		t.Fatal("takeDCC did not accept quoted DCC_LIBEXEC and DCCIFD_ENABLE")
	}
}
