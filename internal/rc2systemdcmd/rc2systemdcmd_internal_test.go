package rc2systemdcmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	profiles  = portagetest.MainLocation + "/profiles/"
	variant   = portagetest.Profile + "/systemd"
	unitsDir  = "/usr/lib/systemd/system/"
	wantedBy  = "[Service]\nExecStart=/bin/true\n[Install]\nWantedBy=multi-user.target\n"
	static    = "[Service]\nExecStart=/bin/true\n"
	wants     = initsys.Units + "/multi-user.target.wants/"
	release   = "6.12.58-gentoo"
	fstabFile = "/etc/fstab"
	dataDisk  = "/dev/vg/data"
)

// fixture is a system that starts with OpenRC: a server with a network interface, sshd, a UPS whose units come with
// USE=systemd, and bridge, which needs broker.
type fixture struct {
	tree *portagetest.Tree
	opts *options
	// devices are the numbers of the block devices, and called holds the arguments of the fake emerge.
	devices map[string]string
	called  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	tree := portagetest.New(t)
	fix := &fixture{tree: tree, opts: nil, devices: map[string]string{}, called: filepath.Join(t.TempDir(), "called")}

	tree.File(profiles+variant+"/parent", "..\n")
	fix.kernel(t, release, "CGROUPS", "DEVTMPFS", "EPOLL", "FHANDLE", "INOTIFY_USER", "NET", "NET_NS", "PROC_FS",
		"SIGNALFD", "SYSFS", "TIMERFD", "UNIX", "AUTOFS_FS", "BLK_DEV_BSG", "CGROUP_BPF", "FANOTIFY", "IPV6", "KCMP",
		"SECCOMP", "SECCOMP_FILTER", "TMPFS_POSIX_ACL", "TMPFS_XATTR", "USER_NS")

	fix.install(
		t,
		"sys-apps/openrc-0.64.4",
		"",
		initsys.Scripts+"/hwclock",
		initsys.Scripts+"/hostname",
		initsys.Scripts+"/local",
	)
	fix.install(t, "net-misc/netifrc-0.7.14", "", initsys.Scripts+"/net.lo", unitsDir+"net@.service")
	fix.install(t, "net-misc/openssh-10.2", "", initsys.Scripts+"/sshd", unitsDir+"sshd.service")
	fix.install(t, "sys-power/nut-2.8.3", "systemd", initsys.Scripts+"/upsd")
	fix.install(t, "net-misc/broker-2.0", "", initsys.Scripts+"/broker", unitsDir+"broker.service")
	fix.install(t, "net-misc/bridge-2.7", "", initsys.Scripts+"/bridge", unitsDir+"bridge.service")

	tree.File(unitsDir+"net@.service", strings.Replace(wantedBy, "/bin/true", "/lib/netifrc -i %I start", 1))
	fix.start(t, "boot", "hwclock", "hostname")
	fix.start(t, "default", "net.eth0", "sshd", "upsd", "bridge", "local")
	vdbtest.Link(t, tree.Dir, initsys.Scripts+"/net.eth0", "net.lo")

	tree.File("/etc/conf.d/hostname", "hostname=\"server\"\n")
	tree.File("/etc/conf.d/hwclock", "clock=\"UTC\"\n")
	tree.File(machineID, strings.Repeat("a", len("a")*32)+"\n")
	tree.File(openRCStarted+"/broker", "")
	tree.File(openRCTree, "depinfo_1_service='broker'\ndepinfo_2_service='bridge'\n"+
		"depinfo_2_ineed_0='broker'\ndepinfo_2_ibefore_0='sshd'\n")

	program := fakeprogram.Write(t, t.TempDir(), "emerge", "echo \"$@\" >"+fix.called+"\ncd "+tree.Dir+" || exit 9\n"+
		"printf systemd >var/db/pkg/sys-power/nut-2.8.3/USE\nprintf '[Install]\\nWantedBy=multi-user.target\\n' "+
		">."+unitsDir+"nut.target\nprintf '[Install]\\nWantedBy=nut.target\\nAlias=upsd.service\\n' >."+
		unitsDir+"nut-server.service\n: >."+systemdProgram)

	fix.opts = &options{
		units: map[string][]string{}, skip: map[string]bool{}, root: tree.Dir, program: program, emerge: []string{"-v"},
		pretend: false,
		device: func(_ *fsroot.Root, name string) (string, bool) {
			number, found := fix.devices[name]

			return number, found
		},
	}

	return fix
}

// kernel makes the running kernel release, with options.
func (f *fixture) kernel(t *testing.T, name string, options ...string) {
	t.Helper()

	f.tree.File("/proc/sys/kernel/osrelease", name+"\n")
	f.tree.File("/boot/config-"+name, "# CONFIG_IDE is not set\nCONFIG_"+strings.Join(options, "=y\nCONFIG_")+"=m\n")
}

// install installs cpv, built without the flag of iuse, with files: scripts, and units that multi-user.target wants.
func (f *fixture) install(t *testing.T, cpv, iuse string, files ...string) {
	t.Helper()

	contents := make([]string, 0, len(files))

	for _, name := range files {
		contents = append(contents, "obj "+name+" 0 1")

		text := "#!/sbin/openrc-run\n"
		if strings.HasPrefix(name, unitsDir) {
			text = wantedBy
		}

		f.tree.File(name, text)
	}

	vdbtest.Install(t, f.tree.Dir, cpv, "0", contents...)
	f.tree.File(path.Join(vdb.DatabaseDir, cpv, "IUSE"), iuse+"\n")
	f.tree.File(path.Join(vdb.DatabaseDir, cpv, "USE"), "amd64\n")
}

// start adds services to a runlevel.
func (f *fixture) start(t *testing.T, level string, names ...string) {
	t.Helper()

	for _, name := range names {
		vdbtest.Link(t, f.tree.Dir, path.Join(initsys.Runlevels, level, name), path.Join(initsys.Scripts, name))
	}
}

func (f *fixture) run(t *testing.T) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), f.opts, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

// read is the file of the tree, or empty.
func (f *fixture) read(t *testing.T, name string) string {
	t.Helper()

	return unitText(f.tree.Root(), name)
}

// snapshot is every path of the tree with its content or its target.
func (f *fixture) snapshot(t *testing.T) string {
	t.Helper()

	var lines []string

	root := f.tree.Root()

	for name, info := range root.Files("/") {
		if info.IsDir() {
			continue
		}

		file := path.Join("/", name)

		target, err := root.Readlink(file)
		if err != nil {
			target = unitText(root, file)
		}

		lines = append(lines, file+": "+target)
	}

	if len(lines) == 0 {
		t.Fatal("the snapshot of the system is empty")
	}

	return strings.Join(lines, "\n")
}

func TestPretendTellsThePlanAndChangesNothing(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)

	opts, err := parse([]string{"--dry-run", "--", "--jobs=2"})
	if err != nil {
		t.Fatal(err)
	}

	fix.opts.pretend, fix.opts.emerge = opts.pretend, opts.emerge
	before := fix.snapshot(t)

	want := `Profile: default/linux/amd64, to default/linux/amd64/systemd
1 package to build again with USE=systemd:
  sys-power/nut
Files to write:
  /etc/hostname: /etc/conf.d/hostname
    | server
  /etc/systemd/system/net@eth0.service.d/openrc.conf: orders the interface eth0
    | # Written by glus rc2systemd, from /etc/conf.d/net.
    | [Unit]
    | After=network-pre.target
    | Wants=network.target
    | Before=network.target network-online.target
  /etc/systemd/system/bridge.service.d/openrc.conf: gives bridge.service what OpenRC gives to bridge
    | # Written by glus rc2systemd, from the service bridge of OpenRC.
    | [Unit]
    | After=broker.service
  /etc/portage/package.use: keeps the init of sysvinit, which starts OpenRC
    | sys-apps/systemd -sysv-utils
Units of the services:
  bridge: bridge.service
  net.eth0: net@eth0.service
  sshd: sshd.service
  upsd: the unit comes with sys-power/nut built with USE=systemd
  broker: broker.service, which bridge needs
4 links to make to enable them
systemd does the work of: hostname hwclock local
Nothing changed: --pretend only tells
`

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Errorf("run() = %d, stderr %q, stdout\n%s\nwant\n%s", status, stderr, stdout, want)
	}

	if fix.snapshot(t) != before {
		t.Error("--pretend changed the system")
	}

	_, err = os.Stat(fix.called)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("--dry-run ran emerge: %v", err)
	}
}

func TestItConvertsTheSystem(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	vdbtest.Dir(t, fix.tree.Dir, packageUse)

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stderr != "" ||
		!strings.HasSuffix(stdout, "The system is ready. To start it with systemd, add init="+systemdProgram+
			" to the command line of the kernel ("+grubText+") and restart; without it, OpenRC starts it\n") {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	called, err := os.ReadFile(fix.called)
	if err != nil || string(called) != "--ask=n --keep-going -v --update --deep --newuse -- @world\n" {
		t.Errorf("emerge got %q, %v", called, err)
	}

	for name, want := range map[string]string{
		"/etc/hostname":           "server\n",
		packageUse + "/" + ownUse: "sys-apps/systemd -sysv-utils\n",
		wants + "sshd.service":    wantedBy,
		wants + "nut.target":      "[Install]\nWantedBy=multi-user.target\n",
		wants + "broker.service":  wantedBy,
	} {
		if got := fix.read(t, name); !strings.HasSuffix(got, want) || got == "" {
			t.Errorf("%s holds %q; want %q at its end", name, got, want)
		}
	}

	root := fix.tree.Root()

	for name, want := range map[string]string{
		"/etc/portage/make.profile":                            "../.." + profiles + variant,
		wants + "net@eth0.service":                             unitsDir + "net@.service",
		initsys.Units + "/nut.target.wants/nut-server.service": unitsDir + "nut-server.service",
		initsys.Units + "/upsd.service":                        unitsDir + "nut-server.service",
	} {
		got, linkErr := root.Readlink(name)
		if linkErr != nil || got != want {
			t.Errorf("%s leads to %q, %v; want %q", name, got, linkErr, want)
		}
	}
}

func TestAnotherRunFindsNothingToDo(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)

	status, stdout, _ := fix.run(t)
	if status != cli.ExitOK {
		t.Fatalf("run() = %d, stdout\n%s", status, stdout)
	}

	before := fix.snapshot(t)

	err := os.Remove(fix.called)
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, _ = fix.run(t)
	_, err = os.Stat(fix.called)

	if status != cli.ExitOK || !errors.Is(err, fs.ErrNotExist) || fix.snapshot(t) != before {
		t.Errorf("a second run() = %d, emerge %v, stdout\n%s", status, err, stdout)
	}
}

// blocker is a change of the fixture that gets in the way of the conversion, and what tells it.
type blocker struct {
	change func(t *testing.T, fix *fixture)
	want   string
}

func TestServicesWithoutUnitAreInTheWay(t *testing.T) {
	t.Parallel()

	checkBlockers(t, map[string]blocker{
		"a service without a unit": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.install(t, "media-video/go2rtc-1.9", "", initsys.Scripts+"/go2rtc", unitsDir+"go2rtc@.service")
				fix.start(t, "default", "go2rtc")
			},
			want: "\n  go2rtc: no unit has its name; those of media-video/go2rtc: go2rtc@.service; its script starts " +
				"no daemon\n",
		},
		"a script of no package": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.tree.File(initsys.Scripts+"/own", "")
				fix.start(t, "default", "own")
			},
			want: "\n  own: no unit has its name, and no package installed its script; its script is not one of OpenRC\n",
		},
		"a package without units": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.install(t, "app-misc/old-1", "", initsys.Scripts+"/old")
				fix.start(t, "default", "old")
			},
			want: "\n  old: app-misc/old installs no unit for it; its script starts no daemon\n",
		},
		"USE turned off in package.use": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.tree.File(packageUse+"/local", "# UPS\nsys-power/nut usb -systemd VIDEO_CARDS: x\n")
			},
			want: "\n  upsd: /etc/portage/package.use/local:2 turns off the flag systemd of sys-power/nut, which installs " +
				"its unit; its script starts no daemon\n",
		},
		"USE turned off in make.conf": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.tree.File("/etc/portage/make.conf", "USE=\"-systemd ssl\"\n")
			},
			want: "\n  upsd: USE of make.conf turns off the flag systemd of sys-power/nut, which installs its unit; " +
				"its script starts no daemon\n",
		},
		"a unit of --unit that is masked": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				vdbtest.Link(t, fix.tree.Dir, initsys.Units+"/ssh.service", masked)
				fix.opts.units["sshd"] = []string{"ssh.service"}
			},
			want: "\n  sshd: --unit names ssh.service, which does not exist or is masked\n",
		},
	})
}

func TestWhatSystemdCannotRunOnIsInTheWay(t *testing.T) {
	t.Parallel()

	checkBlockers(t, map[string]blocker{
		"a profile without a variant": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				vdbtest.Dir(t, fix.tree.Dir, profiles+"split-usr")
				fix.tree.SetProfile(profiles + "split-usr")
			},
			want: "In the way: The profile has no variant for systemd: select another one with eselect profile:\n  " +
				"split-usr\n",
		},
		"an old kernel": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.kernel(t, "4.19.325")
			},
			want: "In the way: The kernel is older than 5.10, the oldest that systemd supports:\n  4.19.325\n",
		},
		"a kernel without options": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.kernel(t, "6.18.1", "CGROUPS", "DEVTMPFS", "EPOLL", "INOTIFY_USER", "NET", "NET_NS", "PROC_FS",
					"SIGNALFD", "SYSFS", "TIMERFD", "UNIX")
			},
			want: "In the way: The kernel 6.18.1 lacks options that systemd needs:\n  FHANDLE\n",
		},
		"settings that cannot be read": {
			change: func(t *testing.T, fix *fixture) {
				t.Helper()
				fix.tree.File("/etc/conf.d/hostname", "if true; then hostname=x; fi\n")
			},
			want: "In the way: Settings that cannot be read:\n",
		},
	})
}

// checkBlockers checks that each blocker is told and leaves the system as it is.
func checkBlockers(t *testing.T, blockers map[string]blocker) {
	t.Helper()

	for name, test := range blockers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fix := newFixture(t)
			test.change(t, fix)
			before := fix.snapshot(t)

			status, stdout, stderr := fix.run(t)
			if status != exitBlocked || stderr != "" || !strings.Contains(stdout, test.want) ||
				!strings.HasSuffix(stdout, blockedText) {
				t.Errorf("run() = %d, stderr %q, stdout\n%s\nwant %q", status, stderr, stdout, test.want)
			}

			if fix.snapshot(t) != before {
				t.Error("run() changed the system")
			}
		})
	}
}

func TestMountsThatSystemdWouldWaitForAreInTheWay(t *testing.T) {
	t.Parallel()

	const record = udevRecords + "/b253:1"

	for name, test := range map[string]struct {
		fstab, record, want string
		there               bool
	}{
		"ready":   {fstab: dataDisk + " /srv xfs noatime 0 0\n", record: "S:vg/data\nG:systemd\n", want: "", there: true},
		"missing": {fstab: dataDisk + " /srv xfs noatime 0 0\n", record: "", want: "are not there", there: false},
		"not ready": {
			fstab: dataDisk + " /srv xfs noatime 0 0\n", record: "E:SYSTEMD_READY=0\n",
			want: "are not ready (SYSTEMD_READY=0)", there: true,
		},
		"without the link": {
			fstab: dataDisk + " /srv xfs noatime 0 0\n", record: "S:mapper/vg-data\n", want: "does not record", there: true,
		},
		"without a record": {fstab: dataDisk + " /srv xfs noatime 0 0\n", record: "", want: "knows nothing", there: true},
		"by its label":     {fstab: "LABEL=data /srv xfs noatime 0 0\n", record: "", want: "are not there", there: true},
		"left out": {
			fstab: "/dev/gone / xfs noatime 0 0\n/dev/gone /mnt xfs noauto 0 0\nserver:/x /net nfs rw 0 0\n" +
				"LABEL=a\\040b /other xfs rw 0 0\n", record: "", want: "", there: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fix := newFixture(t)
			fix.opts.pretend = true
			fix.tree.File(fstabFile, test.fstab)
			vdbtest.Dir(t, fix.tree.Dir, udevRecords)

			if test.record != "" {
				fix.tree.File(record, test.record)
			}

			if test.there {
				fix.devices[dataDisk] = "253:1"
			}

			status, stdout, _ := fix.run(t)
			blocked := strings.Contains(stdout, "systemd would start in the emergency mode:\n  /srv (")

			if blocked != (test.want != "") || !strings.Contains(stdout, test.want) ||
				(status == exitBlocked) != blocked {
				t.Errorf("run() = %d, stdout\n%s\nwant %q", status, stdout, test.want)
			}
		})
	}
}

func TestAMountWithNofailIsOnlyTold(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.tree.File(fstabFile, dataDisk+" /srv xfs noatime,nofail 0 0\n")

	status, stdout, _ := fix.run(t)
	if status != cli.ExitOK ||
		!strings.Contains(stdout, "Note: The devices of these file systems are not there: systemd "+
			"would wait for them, and go on:\n  /srv ("+dataDisk+")\n") {
		t.Errorf("run() = %d, stdout\n%s", status, stdout)
	}
}

func TestPlanCountsBlockedMountsAndServicesButNotNotes(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.tree.File(fstabFile, "/dev/a /a xfs defaults 0 0\n/dev/b /b xfs defaults 0 0\n/dev/c /c xfs nofail 0 0\n")
	fix.tree.File(packageUse+"/local", "sys-power/nut -systemd\n")

	status, stdout, stderr := fix.run(t)
	if status != exitBlocked || stderr != "" ||
		!strings.HasSuffix(stdout, "3 items block the conversion.\n"+pretendText) {
		t.Errorf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}
}

func TestTheOptionsSettleTheServicesWithoutUnit(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.tree.File(initsys.Scripts+"/own", "")
	fix.tree.File(initsys.Scripts+"/cam", "")
	fix.tree.File(unitsDir+"cam@.service", wantedBy)
	fix.start(t, "default", "own", "cam")
	fix.opts.skip["own"] = true
	fix.opts.units["cam"] = []string{"cam@door.service"}

	status, stdout, _ := fix.run(t)
	if status != cli.ExitOK || !strings.Contains(stdout, "\n  cam: cam@door.service\n") ||
		!strings.Contains(stdout, "Note: Services that --skip leaves without a unit:\n  own\n") {
		t.Errorf("run() = %d, stdout\n%s", status, stdout)
	}
}

func TestTheNotesTellWhatToLookAt(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.pretend = true
	fix.tree.File("/etc/conf.d/sshd", "rc_need=\"vpn\"\nSSHD_OPTS=\"-p 22\"\n")
	fix.tree.File("/etc/conf.d/bridge", "# nothing set\n")
	fix.tree.File("/etc/conf.d/broker", "OPTS=1\n")
	fix.tree.File(unitsDir+"broker.service", "[Service]\nEnvironmentFile=/etc/conf.d/broker\n"+wantedBy)
	fix.tree.File("/etc/logrotate.d/sshd", "postrotate\n/etc/init.d/sshd reload\n")
	fix.tree.File("/etc/logrotate.d/both", "systemctl reload x || rc-service x reload\n")
	fix.tree.File("/etc/logrotate.d/none", "# rc-service x reload\n")
	fix.tree.File(inittab, "c1:12345:respawn:/sbin/agetty 38400 tty1 linux\ns0:12345:respawn:/sbin/agetty 9600 ttyS0\n"+
		"mon:2345:respawn:/usr/bin/watcher --token secret\nx:a:once:/usr/bin/startDM\n")
	fix.tree.File(unitsDir+"serial-getty@.service", "[Install]\nWantedBy=getty.target\n")
	vdbtest.Link(t, fix.tree.Dir, wants+"old.service", unitsDir+"old.service")
	vdbtest.Link(t, fix.tree.Dir, initsys.Units+"/getty.target.wants/getty@tty1.service", unitsDir+"getty@.service")
	fix.install(t, "app-misc/stray-1", "", initsys.Scripts+"/stray", unitsDir+"stray.service")
	fix.tree.File(openRCStarted+"/stray", "")
	fix.install(t, "sys-fs/eudev-3.2.14", "")

	_, stdout, _ := fix.run(t)

	for _, want := range []string{
		"carry them over with systemctl edit:\n  /etc/conf.d/sshd (SSHD_OPTS), by sshd.service\nNote:",
		"which glus cannot give to their units:\n  sshd: rc_need=vpn\nNote:",
		"if nothing else starts them:\n  stray: stray.service\nNote:",
		"no service of the runlevels has:\n  old.service\nNote:",
		"Files that call OpenRC:\n  /etc/logrotate.d/sshd\nNote:",
		"which need a unit:\n  mon: /usr/bin/watcher\nNote:",
		"\n  agetty.ttyS0: serial-getty@ttyS0.service\n",
		"\n  sys-fs/eudev\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("run() does not tell %q in\n%s", want, stdout)
		}
	}
}

func TestAnUpdateThatFailsLeavesTheConversionToBeRunAgain(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.opts.program = fakeprogram.Write(t, t.TempDir(), "emerge", "exit 7")

	status, stdout, _ := fix.run(t)
	if status != 7 || !strings.HasSuffix(stdout, unreadyText) {
		t.Errorf("run() with a failed emerge = %d, stdout\n%s", status, stdout)
	}

	// The update ends well, and brings neither systemd nor the units.
	fix.opts.program = fakeprogram.Write(t, t.TempDir(), "emerge", "exit 0")

	status, stdout, _ = fix.run(t)
	if status != exitBlocked || !strings.Contains(stdout, "In the way: Services still without a unit:\n  upsd: ") ||
		!strings.Contains(
			stdout,
			"In the way: systemd is not installed:\n",
		) || !strings.HasSuffix(stdout, unreadyText) {
		t.Errorf("run() without the units = %d, stdout\n%s", status, stdout)
	}
}

func TestOnlyASystemWithOpenRCIsConverted(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	vdbtest.Dir(t, fix.tree.Dir, initsys.SystemdBooted)

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stdout != "systemd runs this system: nothing to convert\n" || stderr != "" {
		t.Errorf("run() with systemd = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	fix.opts.root = portagetest.New(t).Dir

	status, stdout, stderr = fix.run(t)
	if status != cli.ExitIncomplete || stdout != "" || stderr != command+": "+errInit.Error()+"\n" {
		t.Errorf("run() without runlevels = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestParse(t *testing.T) {
	t.Parallel()

	opts, err := parse([]string{
		"-p", "--unit=a=b.service,c@1.socket", "--unit=a=d.timer", "--skip=e", "--", "--ask",
	})
	if err != nil || !opts.pretend || !opts.skip["e"] || !slices.Equal(opts.emerge, []string{"--ask"}) ||
		!slices.Equal(opts.units["a"], []string{"b.service", "c@1.socket", "d.timer"}) {
		t.Errorf("parse() = %+v, %v", opts, err)
	}

	for _, arg := range []string{
		"--unit=a", "--unit==b.service", "--unit=a=b", "--unit=a=b.service,../c.service", "--skip=", "--skip=a/b", "word",
	} {
		_, err := parse([]string{arg})
		if err == nil {
			t.Errorf("parse(%q) takes it", arg)
		}
	}

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{"--help"}, &stdout, &stderr)
	if status != cli.ExitOK || stdout.String() != usage || stderr.Len() != 0 {
		t.Errorf("Run(--help) = %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}
}

func TestMisplacedPretendCannotStartAConversion(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"-p", "-pv", "--pretend", "--dry-run"} {
		for _, args := range [][]string{{"--", "--jobs=2", arg}, {"--skip", arg}} {
			_, err := parse(args)
			if err == nil {
				t.Errorf("parse(%q) would change the system", args)
			}
		}
	}
}

func TestBlockDevice(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File("/dev/file", "")

	for _, name := range []string{"/dev/file", "/dev/gone"} {
		if number, found := blockDevice(fix.tree.Root(), name); found {
			t.Errorf("blockDevice(%s) = %q; want none", name, number)
		}
	}

	root, err := fsroot.New("/")
	if err != nil {
		t.Fatal(err)
	}

	if number, found := blockDevice(root, "/dev/null"); found {
		t.Errorf("blockDevice(/dev/null) = %q, a character device", number)
	}
}
