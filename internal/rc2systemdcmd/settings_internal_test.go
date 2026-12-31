package rc2systemdcmd

import (
	"bytes"
	"compress/gzip"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// settings are the settings of the fixture, by the name of their file.
func (f *fixture) settings(t *testing.T) map[string]setting {
	t.Helper()

	found, err := readSystem(t.Context(), f.tree.Root(), f.opts)
	if err != nil {
		t.Fatal(err)
	}

	list, problems := found.settings()
	if len(problems) > 0 {
		t.Fatalf("settings() = %q", problems)
	}

	byName := map[string]setting{}
	for _, item := range list {
		byName[item.name] = item
	}

	return byName
}

func TestSettingsFollowTheFilesOfOpenRC(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.install(
		t,
		"sys-apps/openrc-0.64.5",
		"",
		initsys.Scripts+"/keymaps",
		initsys.Scripts+"/consolefont",
		initsys.Scripts+"/modules",
	)
	fix.start(t, "boot", "keymaps", "consolefont", "modules")
	fix.tree.File("/etc/conf.d/keymaps", "keymap=\"es euro2\"\n")
	fix.tree.File("/etc/conf.d/consolefont", "consolefont=\"default8x16\"\n#unicodemap=\"iso01\"\n")
	fix.tree.File("/etc/conf.d/modules", "modules=\"nct6775 dummy\"\nmodule_dummy_args=\"numdummies=2\"\n")
	fix.tree.File("/etc/conf.d/hwclock", "clock=\"local\"\n")
	fix.tree.File(adjtime, "0.5 1700000000 0.0\n1700000000\nUTC\n")
	fix.tree.File(sysctlConf, "vm.swappiness = 10\n")
	fix.tree.File(machineID, "\n")
	fix.tree.File(initsys.LocalScripts+"/README", "")

	found := fix.settings(t)

	for name, want := range map[string]string{
		"/etc/vconsole.conf":              "KEYMAP=es\nFONT=default8x16\n",
		"/etc/modules-load.d/openrc.conf": "nct6775\ndummy\n",
		"/etc/modprobe.d/openrc.conf":     "options dummy numdummies=2\n",
		adjtime:                           "0.5 1700000000 0.0\n1700000000\nLOCAL\n",
	} {
		if found[name].content != want {
			t.Errorf("%s = %q; want %q", name, found[name].content, want)
		}
	}

	if got := found["/etc/sysctl.d/99-sysctl.conf"].target; got != "../sysctl.conf" {
		t.Errorf("99-sysctl.conf leads to %q", got)
	}

	if got := found[machineID].content; len(got) != 33 || strings.Contains(got, "-") {
		t.Errorf("machine-id = %q", got)
	}

	if _, written := found[initsys.Units+"/"+localUnit]; written {
		t.Error("a unit runs /etc/local.d without scripts")
	}
}

func TestModulesOfTheKernelThatRunsAreKept(t *testing.T) {
	t.Parallel()

	// OpenRC takes the variable of the most specific version of the kernel that runs, 6.12.58-gentoo.
	fix := newFixture(t)
	fix.install(t, "sys-apps/openrc-0.64.5", "", initsys.Scripts+"/modules")
	fix.start(t, "boot", "modules")
	fix.tree.File("/etc/conf.d/modules", "modules=\"dummy\"\nmodules_6=\"loop\"\nmodules_6_12=\"nct6775 loop\"\n"+
		"modules_6_1=\"tun\"\nmodule_loop_args=\"max_loop=8\"\nmodule_loop_args_6_12_58_gentoo=\"max_loop=64\"\n"+
		"module_nct6775_args_6=\"fan_debounce=1\"\nmodule_tun_args_5_15=\"old=1\"\n")

	found := fix.settings(t)

	for name, want := range map[string]string{
		"/etc/modules-load.d/openrc.conf": "nct6775\nloop\n",
		"/etc/modprobe.d/openrc.conf":     "options loop max_loop=64\noptions nct6775 fan_debounce=1\n",
	} {
		if found[name].content != want {
			t.Errorf("%s = %q; want %q", name, found[name].content, want)
		}
	}
}

func TestSettingsLeaveWhatTheSystemHas(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File("/etc/hostname", "other\n")
	fix.tree.File("/etc/conf.d/hwclock", "clock=\"local\"\n")
	fix.tree.File(adjtime, "0.0 0 0.0\n0\nLOCAL\n")
	fix.tree.File(sysctlConf, "vm.swappiness = 10\n")
	fix.tree.File(packageUse, "sys-apps/systemd sysv-utils\n*/* -sysv-utils\n")
	fix.install(t, "sys-apps/systemd-261.2", sysvUtils)
	vdbtest.Link(t, fix.tree.Dir, "/usr/lib/sysctl.d/99-sysctl.conf", "../../../etc/sysctl.conf")

	found := fix.settings(t)
	for _, name := range []string{"/etc/hostname", adjtime, "/etc/sysctl.d/99-sysctl.conf", packageUse, machineID} {
		if item, written := found[name]; written {
			t.Errorf("settings() writes %s again: %q", name, item.content)
		}
	}
}

func TestLocalScriptsGetAUnit(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)

	vdbtest.Dir(t, fix.tree.Dir, initsys.LocalScripts)
	fakeprogram.Write(t, fix.tree.Dir+initsys.LocalScripts, "routes.start", "true")

	status, stdout, stderr := fix.run(t)
	if status != 0 || stderr != "" {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	file := initsys.Units + "/" + localUnit
	if text := fix.read(t, file); text != localUnitText {
		t.Errorf("%s = %q", file, text)
	}

	got, err := fix.tree.Root().Readlink(wants + localUnit)
	if err != nil || got != file {
		t.Errorf("%s is enabled by a link to %q, %v", localUnit, got, err)
	}
}

func TestInterfacesKeepTheirOrder(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.start(t, "default", "net.ppp0", "net.br-lan")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/net.ppp0", "net.lo")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/net.br-lan", "net.lo")
	vdbtest.Dir(t, fix.tree.Dir, "/sys/class/net/br-lan/device")
	fix.tree.File("/etc/conf.d/net", "password_ppp0=\"secret\"\nrc_net_ppp0_need=\"net.eth0 vpn\"\n"+
		"rc_net_ppp0_provide=\"!net\"\nrc_net_br_lan_use=\"net.eth0\"\nrc_net_br_lan_before=\"sshd\"\n")

	found := fix.settings(t)
	head := written + ", from /etc/conf.d/net.\n[Unit]\nAfter=network-pre.target\n"

	for name, want := range map[string]string{
		"net@ppp0.service": head + "Requires=net@eth0.service\nAfter=net@eth0.service\n",
		`net@br\x2dlan.service`: head + `Wants=sys-subsystem-net-devices-br\x2dlan.device` + "\n" +
			`After=sys-subsystem-net-devices-br\x2dlan.device` + "\n" +
			"Wants=net@eth0.service\nAfter=net@eth0.service\nBefore=sshd.service\n" +
			"Wants=network.target\nBefore=network.target network-online.target\n",
	} {
		if got := found[initsys.Units+"/"+name+".d/openrc.conf"].content; got != want {
			t.Errorf("the order of %s =\n%s\nwant\n%s", name, got, want)
		}
	}
}

func TestTheSettingsOfRCConfOrderServicesToo(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.start(t, "default", "net.ppp0")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/net.ppp0", "net.lo")
	fix.tree.File("/etc/rc.conf", "rc_net_ppp0_need=\"net.eth0\"\nrc_net_tap0_provide=\"!net\"\n#rc_need=\"vpn\"\n")
	fix.tree.File("/etc/rc.conf.d/ppp.conf", "rc_net_ppp0_provide=\"!net\"\n")
	fix.tree.File("/etc/rc.conf.d/README", "rc_net_ppp0_before=\"sshd\"\n")
	fix.tree.File("/etc/conf.d/bridge", "rc_bridge_after=\"sshd\"\nrc_other_need=\"sshd\"\n")

	found, err := readSystem(t.Context(), fix.tree.Root(), fix.opts)
	if err != nil {
		t.Fatal(err)
	}

	want := written + ", from /etc/conf.d/net.\n[Unit]\nAfter=network-pre.target\n" +
		"Requires=net@eth0.service\nAfter=net@eth0.service\n"
	if got := found.interfaceOrder("ppp0"); got != want {
		t.Errorf("the order of ppp0 =\n%s\nwant\n%s", got, want)
	}

	index := slices.IndexFunc(found.items, func(item service) bool { return item.name == "bridge" })

	item := found.items[index]
	if !slices.Equal(item.order, []string{"After=sshd.service broker.service"}) || len(found.ordered()) > 0 {
		t.Errorf("the order of bridge = %q, without %q", item.order, item.lost)
	}
}

func TestPackageUseKeepsItsLines(t *testing.T) {
	t.Parallel()

	const line = "sys-apps/systemd -sysv-utils\n"

	for text, want := range map[string]string{
		"":                       line,
		"app-misc/tool flag":     "app-misc/tool flag\n" + line,
		"app-misc/tool -flag\n":  "app-misc/tool -flag\n" + line,
		"sys-apps/systemd ssl\n": "sys-apps/systemd ssl\n" + line,
		// The configuration already keeps the flag off, before systemd is installed.
		line + "app-misc/tool a\n":             "",
		"*/* -sysv-utils\n":                    "",
		">=sys-apps/systemd-250 -sysv-utils\n": "",
		line + "sys-apps/systemd sysv-utils\n": line + "sys-apps/systemd sysv-utils\n" + line,
	} {
		fix := newFixture(t)
		fix.tree.File(packageUse, text)

		if got := fix.settings(t)[packageUse].content; got != want {
			t.Errorf("package.use %q becomes %q; want %q", text, got, want)
		}
	}
}

func TestPackagesThatServicesNeedGetUSEOfSystemd(t *testing.T) {
	t.Parallel()

	const init = "sys-apps/systemd -sysv-utils\n"

	fix := newFixture(t)
	// nut would bring the unit of upsd, bridge has one that waits for its notice, and nothing needs that of broker.
	for _, cpv := range []string{"net-misc/bridge-2.7", "net-misc/broker-2.0"} {
		fix.tree.File(path.Join(vdb.DatabaseDir, cpv, "IUSE"), "+systemd\n")
	}

	fix.tree.File(unitsDir+"bridge.service", "[Service]\nType=notify\n"+wantedBy)
	fix.tree.File("/etc/portage/make.conf", "USE=\"-systemd\"\n")
	fix.tree.File(packageUse+"/local", "sys-power/nut usb -systemd\n")

	const want = written + ": what systemd needs, and sysvinit until the kernel gets init=" + systemdProgram + ".\n" +
		init + "net-misc/bridge systemd\nsys-power/nut systemd\n"

	status, stdout, stderr := fix.run(t)
	if got := fix.read(t, packageUse+"/"+ownUse); status != 0 || stderr != "" || got != want ||
		!strings.Contains(
			stdout,
			"2 packages to build again with USE=systemd:\n  net-misc/bridge\n  sys-power/nut\n",
		) ||
		!strings.Contains(stdout, "builds without systemd:\n  net-misc/broker: USE of make.conf\n") {
		t.Fatalf("run() = %d, stderr %q, the flags are\n%s\nwith the plan\n%s", status, stderr, got, stdout)
	}

	before := fix.snapshot(t)
	fix.run(t)

	if fix.snapshot(t) != before {
		t.Error("another run changed the system")
	}

	// Without a directory, the lines go after those of the user.
	single := newFixture(t)
	single.tree.File(packageUse, "sys-power/nut -systemd")

	if got := single.settings(t)[packageUse].content; got != "sys-power/nut -systemd\n"+init+"sys-power/nut systemd\n" {
		t.Errorf("package.use becomes %q", got)
	}
}

func TestFindUnit(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File(unitsDir+"smb.service", wantedBy)
	vdbtest.Link(t, fix.tree.Dir, unitsDir+"smbd.service", "smb.service")
	vdbtest.Link(t, fix.tree.Dir, initsys.Units+"/sshd.service", unitfile.Masked)

	root := fix.tree.Root()

	for name, want := range map[string]unitfile.Unit{
		"smbd.service":     {Name: "smb.service", File: unitsDir + "smb.service"},
		"net@eth0.service": {Name: "net@eth0.service", File: unitsDir + "net@.service"},
		"sshd.service":     {Name: "", File: ""},
		"gone.service":     {Name: "", File: ""},
	} {
		if got, found := unitfile.Find(root, name); got != want || found != (want.Name != "") {
			t.Errorf("findUnit(%s) = %+v, %t; want %+v", name, got, found, want)
		}
	}
}

func TestEnablingFollowsTheInstallSection(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File(
		unitsDir+"cups.service",
		static+"[Install]\nWantedBy=gone.target\nWantedBy=\nWantedBy=printer.target \\\n"+
			" multi-user.target\n# RequiredBy=x.target\nRequiredBy=lpd.service\nAlias=gone.service\nAlias=\n"+
			"Alias=print.service\nAlso=cups.socket cups.service\n",
	)
	fix.tree.File(unitsDir+"cups.socket", "[Install]\nWantedBy=sockets.target\nUpheldBy=cups.service\n")
	fix.tree.File(unitsDir+"vpn@.service", "[Install]\nWantedBy=site-%i.target\nAlias=tunnel@.service\n")
	fix.tree.File(
		unitsDir+"web.service",
		"[Install]\nWantedBy=one.target \\\n# Not a name\n two.target\nAlias=www.service\n",
	)
	fix.tree.File(initsys.Units+"/web.service.d/override.conf", "[Install]\nAlias=\nWantedBy=three.target\n")

	root := fix.tree.Root()

	for name, want := range map[string][]string{
		"cups.service": {
			"printer.target.wants/cups.service", "multi-user.target.wants/cups.service", "lpd.service.requires/cups.service",
			"print.service", "sockets.target.wants/cups.socket", "cups.service.upholds/cups.socket",
		},
		"web.service": {
			"one.target.wants/web.service", "two.target.wants/web.service", "three.target.wants/web.service",
		},
		"vpn@office.service": {"site-office.target.wants/vpn@office.service", "tunnel@office.service"},
	} {
		item, _ := unitfile.Find(root, name)
		links := unitfile.Enabling(root, item, map[string]bool{})
		got := make([]string, 0, len(links))

		for _, made := range links {
			got = append(got, strings.TrimPrefix(made.Name, initsys.Units+"/"))
		}

		if !slices.Equal(got, want) {
			t.Errorf("enabling(%s) = %q; want %q", name, got, want)
		}
	}
}

func TestStackedRunlevelsCount(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.start(t, "office", "vpn")
	vdbtest.Link(t, fix.tree.Dir, initsys.Runlevels+"/default/office", "../office")
	vdbtest.Link(t, fix.tree.Dir, initsys.Runlevels+"/office/default", "../default")

	want := []string{"bridge", "hostname", "hwclock", "local", "net.eth0", "sshd", "upsd", "vpn"}
	if got := services(fix.tree.Root()); !slices.Equal(got, want) {
		t.Errorf("services() = %q; want %q", got, want)
	}
}

func TestTheLastLineOfPackageUseCounts(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.tree.File("/etc/portage/make.conf", "USE=\"-systemd\"\n")
	fix.tree.File(packageUse+"/10-all", "*/* -systemd\n")
	fix.tree.File(packageUse+"/20-local", ">=sys-power/nut-2 systemd\n<sys-power/nut-2 -systemd\n")

	status, stdout, _ := fix.run(t)
	if status != 0 ||
		!strings.Contains(stdout, "\n  upsd: the unit comes with sys-power/nut built with USE=systemd\n") {
		t.Errorf("run() = %d, stdout\n%s", status, stdout)
	}
}

// A setting may be a link to where the administrator keeps the configuration: the file there gets the new content.
// A link to what is no file, as the /dev/null that masks a unit, gives way to the setting.
func TestASettingIsWrittenWhereItsLinkLeads(t *testing.T) {
	t.Parallel()

	const (
		kept  = "/root/config/package.use"
		clock = "/etc/adjtime"
		null  = "/dev/null"
	)

	fix := newFixture(t)
	dir := fix.tree.Dir
	fix.tree.File(kept, "app-misc/tool flag\n")
	vdbtest.Link(t, dir, packageUse, "../../root/config/package.use")
	vdbtest.Dir(t, dir, null)
	vdbtest.Link(t, dir, clock, null)

	convert := conversion{root: fix.tree.Root(), opts: fix.opts, stdout: nil, stderr: nil, emerge: nil}

	todo, err := convert.plan(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	todo.settings, todo.links = []setting{
		{
			name:    packageUse,
			content: "new\n",
			target:  "",
			from:    "",
			like:    "",
		},
		{name: clock, content: "UTC\n", target: "", from: "", like: ""},
	}, nil

	err = convert.write(todo)
	if err != nil {
		t.Fatal(err)
	}

	root := fix.tree.Root()

	target, err := root.Readlink(packageUse)
	if err != nil || target != "../../root/config/package.use" || fix.read(t, kept) != "new\n" {
		t.Errorf("%s leads to %q, %v, and %s holds %q", packageUse, target, err, kept, fix.read(t, kept))
	}

	_, err = root.Readlink(clock)
	if err == nil || fix.read(t, clock) != "UTC\n" {
		t.Errorf("%s is still a link, or holds %q", clock, fix.read(t, clock))
	}
}

func TestKernelOptionsComeFromTheRunningKernelFirst(t *testing.T) {
	t.Parallel()

	var packed bytes.Buffer

	writer := gzip.NewWriter(&packed)

	_, err := writer.Write([]byte("CONFIG_NET=y\nCONFIG_KCMP=m\n# CONFIG_IPV6 is not set\nCONFIG_HZ=100\n"))
	if err != nil {
		t.Fatal(err)
	}

	err = writer.Close()
	if err != nil {
		t.Fatal(err)
	}

	fix := newFixture(t)
	fix.tree.File("/proc/config.gz", packed.String())

	want := map[string]bool{"NET": true, "KCMP": true}
	if got := kernelOptions(fix.tree.Root(), release); !maps.Equal(got, want) {
		t.Errorf("kernelOptions() = %v; want %v", got, want)
	}

	// One that cannot be unpacked leaves the file of /boot.
	fix.tree.File("/proc/config.gz", "CONFIG_NET=y\n")

	if got := kernelOptions(fix.tree.Root(), release); !got["CGROUPS"] || got["IDE"] {
		t.Errorf("kernelOptions() with a broken config.gz = %v", got)
	}
}

func TestAUPSGetsItsTargetToo(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.tree.File(unitsDir+"nut.target", "[Install]\nWantedBy=multi-user.target\n")
	fix.tree.File(unitsDir+"nut-server.service", "[Install]\nWantedBy=nut.target\n")

	_, stdout, _ := fix.run(t)
	if !strings.Contains(stdout, "\n  upsd: nut.target, nut-server.service\n") {
		t.Errorf("run() stdout\n%s", stdout)
	}
}

func TestLoopbackKeepsItsServiceOnlyWithSettings(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.start(t, "boot", "net.lo")
	fix.tree.File("/etc/conf.d/net", "config_eth0=\"dhcp\"\n#config_lo=\"192.0.2.1/32\"\n")

	const line = "\n  net.lo: net@lo.service\n"

	_, stdout, _ := fix.run(t)
	if strings.Contains(stdout, line) ||
		!strings.Contains(stdout, "systemd does the work of: hostname hwclock local net.lo\n") {
		t.Errorf("run() without settings of lo\n%s", stdout)
	}

	fix.tree.File("/etc/conf.d/net", "config_lo=\"192.0.2.1/32\"\n")

	_, stdout, _ = fix.run(t)
	if !strings.Contains(stdout, line) {
		t.Errorf("run() with settings of lo\n%s", stdout)
	}
}

func TestCronWhoseJobsAreTimersDoesNotStart(t *testing.T) {
	t.Parallel()

	const (
		timer = initsys.Units + "/backup.timer"
		job   = " from /etc/crontab:3 of "
	)

	fix := newFixture(t)
	fix.opts.pretend = true

	for _, cron := range []string{crontab.Fcron, crontab.Cronie} {
		fix.install(t, "sys-process/"+cron+"-3", "", initsys.Scripts+"/"+cron, unitsDir+cron+".service")
		fix.start(t, "default", cron)
	}

	fix.tree.File(timer, crontab.Written+job+crontab.Fcron+"\n[Timer]\nOnCalendar=daily\n")

	// Nothing starts the timer yet, so the cron still has its jobs.
	const both = "\n  cronie: cronie.service\n  fcron: fcron.service\n"

	_, stdout, _ := fix.run(t)
	if !strings.Contains(stdout, both) {
		t.Errorf("run() stdout\n%s\nwant %q", stdout, both)
	}

	vdbtest.Link(t, fix.tree.Dir, initsys.Units+"/timers.target.wants/backup.timer", timer)

	_, stdout, _ = fix.run(t)
	if strings.Contains(stdout, "fcron.service") || !strings.Contains(stdout, "\n  cronie: cronie.service\n") ||
		!strings.Contains(stdout, "systemd does the work of: fcron hostname hwclock local\n") {
		t.Errorf("run() with the jobs of fcron as timers, stdout\n%s", stdout)
	}
}

// OpenRC takes the clock for the local time unless clock is UTC in capitals.
func TestTheClockFollowsOpenRC(t *testing.T) {
	t.Parallel()

	for text, local := range map[string]bool{
		"": false, "clock=\"UTC\"\n": false, "clock=\"utc\"\n": true, "clock=\"local\"\n": true,
		"clock=\"localtime\"\n": true, "clock=\"Local Time\"\n": true, "CLOCK=\"local\"\n": true,
	} {
		fix := newFixture(t)
		fix.tree.File("/etc/conf.d/hwclock", text)

		got := fix.settings(t)[adjtime].content
		if strings.HasSuffix(got, "\nLOCAL\n") != local {
			t.Errorf("with %q, %s = %q; want the local time: %t", text, adjtime, got, local)
		}
	}
}

// OpenRC starts what a service wants, in a runlevel or not.
func TestAServiceThatAnotherWantsIsEnabled(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.install(t, "net-misc/queue-1.0", "", initsys.Scripts+"/queue", unitsDir+"queue.service")
	fix.tree.File(openRCStarted+"/queue", "")
	fix.tree.File(openRCTree, "depinfo_1_service='broker'\ndepinfo_2_service='bridge'\n"+
		"depinfo_2_ineed_0='broker'\ndepinfo_2_iwant_0='queue'\ndepinfo_3_service='queue'\n")

	status, stdout, stderr := fix.run(t)
	if status != 0 {
		t.Fatalf("status %d\n%s\n%s", status, stdout, stderr)
	}

	_, err := fix.tree.Root().Lstat(wants + "queue.service")
	if err != nil {
		t.Errorf("queue, which bridge wants, does not start: %v\n%s", err, stdout)
	}
}

// The order of a bridge comes from depend_br0, or from the old name of the setting, which OpenRC still reads.
func TestABridgeWaitsForItsPorts(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/net.br0", "net.lo")
	fix.start(t, "default", "net.br0")
	fix.tree.File("/etc/conf.d/net", "bridge_br0=\"eth0\"\nrc_need_br0=\"net.eth0\"\n")
	fix.tree.File(openRCTree, "depinfo_1_service='net.eth0'\ndepinfo_1_iprovide_0='net'\n"+
		"depinfo_2_service='net.br0'\ndepinfo_2_ineed_0='net.eth0'\ndepinfo_2_iprovide_0='net'\n")

	got := fix.settings(t)["/etc/systemd/system/net@br0.service.d/openrc.conf"].content
	if !strings.Contains(got, "After=net@eth0.service") {
		t.Errorf("the bridge does not wait for its port:\n%s", got)
	}
}

// Nothing orders the bridge in OpenRC, where udev has found every device by then.
func TestABridgeWaitsForTheDevicesOfItsPorts(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/net.br0", "net.lo")
	fix.start(t, "default", "net.br0")
	fix.tree.File("/etc/conf.d/net", "bridge_br0=\"eth0\"\n")
	vdbtest.Dir(t, fix.tree.Dir, "/sys/devices/pci0/net/eth0")
	vdbtest.Dir(t, fix.tree.Dir, "/sys/devices/pci0/net/eth0/device")
	vdbtest.Link(t, fix.tree.Dir, "/sys/class/net/eth0", "/sys/devices/pci0/net/eth0")
	vdbtest.Dir(t, fix.tree.Dir, "/sys/devices/virtual/net/br0")
	vdbtest.Link(t, fix.tree.Dir, "/sys/devices/virtual/net/br0/lower_eth0", "/sys/devices/pci0/net/eth0")
	vdbtest.Link(t, fix.tree.Dir, "/sys/class/net/br0", "/sys/devices/virtual/net/br0")

	got := fix.settings(t)["/etc/systemd/system/net@br0.service.d/openrc.conf"].content
	if !strings.Contains(got, "sys-subsystem-net-devices-eth0.device") {
		t.Errorf("the bridge does not wait for the device of its port:\n%s", got)
	}
}

// OpenRC built with USE=newnet brings up the network itself, from /etc/conf.d/network, which systemd does not read.
func TestTheNetworkOfOpenRCIsInTheWay(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.install(t, "sys-apps/openrc-0.64.4", "", initsys.Scripts+"/hwclock", initsys.Scripts+"/hostname",
		initsys.Scripts+"/local", initsys.Scripts+"/network", initsys.Scripts+"/staticroute", initsys.Scripts+"/user")
	fix.tree.File("/etc/conf.d/network", "ifconfig_eth0=\"192.0.2.10 netmask 255.255.255.0\"\n")
	fix.tree.File("/etc/conf.d/staticroute", "staticroute=\"net 198.51.100.0 netmask 255.255.255.0 gw 192.0.2.2\"\n")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/user.alice", "user")
	fix.start(t, "boot", "network", "staticroute")
	fix.start(t, "default", "user.alice")

	fix.opts.pretend = true

	status, stdout, stderr := fix.run(t)
	if status != 1 {
		t.Errorf("status %d; want 1: systemd does not bring up that network\n%s\n%s", status, stdout, stderr)
	}

	_, blockers, _ := strings.Cut(stdout, "In the way: ")

	for _, name := range []string{"network", "staticroute", "user.alice"} {
		if !strings.Contains(blockers, "\n  "+name+": ") {
			t.Errorf("the blockers do not name %s:\n%s", name, blockers)
		}
	}
}

// A file of the user with the name that glus gives to its link.
func TestTheSysctlSettingsOfTheUserStay(t *testing.T) {
	t.Parallel()

	const own = "/etc/sysctl.d/99-sysctl.conf"

	fix := newFixture(t)
	fix.tree.File("/etc/sysctl.conf", "# Settings of the kernel\n")
	fix.tree.File(own, "net.ipv4.ip_forward=1\n")

	status, stdout, stderr := fix.run(t)
	if status != 0 {
		t.Fatalf("status %d\n%s\n%s", status, stdout, stderr)
	}

	if got := fix.read(t, own); got != "net.ipv4.ip_forward=1\n" {
		t.Errorf("%s = %q; the settings of the user are lost", own, got)
	}
}

// OpenRC still runs local_start of /etc/conf.d/local, and only advises to move it.
func TestTheFunctionsOfLocalAreTold(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File("/etc/conf.d/local", "local_start() {\n\t/sbin/ip route add 198.51.100.0/24 via 192.0.2.2\n}\n")

	fix.opts.pretend = true

	status, stdout, stderr := fix.run(t)
	if !strings.Contains(stdout+stderr, "/etc/conf.d/local") {
		t.Errorf("status %d, and nothing tells that local_start is lost\n%s\n%s", status, stdout, stderr)
	}
}

// The unit of netifrc reads /etc/conf.d/net alone, and OpenRC the file of the interface too.
func TestTheFileOfAnInterfaceIsInTheWay(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File("/etc/conf.d/net.eth0", "config_eth0=\"192.0.2.10/24\"\nroutes_eth0=\"default via 192.0.2.1\"\n")

	fix.opts.pretend = true

	status, stdout, stderr := fix.run(t)
	if !strings.Contains(stdout+stderr, "/etc/conf.d/net.eth0") {
		t.Errorf("status %d, and nothing tells that net@eth0.service does not read /etc/conf.d/net.eth0\n%s\n%s",
			status, stdout, stderr)
	}
}

// start-stop-daemon opens a session of PAM for a daemon with a user, which gives it the limits of /etc/security.
func TestTheLimitsOfPAMAreTold(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.worker(t)
	fix.tree.File("/etc/pam.d/start-stop-daemon", "account required pam_permit.so\nsession include system-services\n")
	fix.tree.File("/etc/security/limits.conf", "# limits\nworker - nofile 65536\n")
	fix.tree.File("/etc/security/limits.d/50-comment.conf", "# nothing\n")

	fix.opts.pretend = true

	status, stdout, stderr := fix.run(t)
	if !strings.Contains(stdout, "/etc/security/limits.conf") || strings.Contains(stdout, "50-comment") {
		t.Errorf("status %d, and nothing tells that the limits of worker are lost\n%s\n%s", status, stdout, stderr)
	}
}

func TestSysctlRecognizesSymlinkedSysctlConfAndKeepsUserOverride(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File("/etc/conf/sysctl.conf", "net.ipv4.ip_forward = 1\n")
	vdbtest.Link(t, fix.tree.Dir, sysctlConf, "/etc/conf/sysctl.conf")
	vdbtest.Link(t, fix.tree.Dir, "/etc/sysctl.d/99-sysctl.conf", "../sysctl.conf")

	var sys system

	sys.root, sys.opts = fix.tree.Root(), fix.opts

	got, err := sys.sysctl()
	if err != nil || len(got) != 0 {
		t.Fatalf("sysctl() with symlinked sysctl.conf already linked = %+v, %v; want none", got, err)
	}
}
