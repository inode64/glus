package updatecmd

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
)

// newDebianFixture is a fixture of a Debian system, whose glus.yml, in the directory of glus's settings there,
// holds conf.
func newDebianFixture(t *testing.T, conf string) *fixture {
	t.Helper()

	fix := newFixture(t, "")
	fix.sys.release = distro.Parse("ID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n")
	fix.write(t, "etc/glus/"+confFile, conf)

	return fix
}

func TestDebianRefusesTheOptionsOfPortage(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")

	for _, args := range [][]string{
		{"--world"}, {"-Sb", onlyMode}, {"--exclude=sys-kernel/*"}, {"--rebuild", "dev-ruby"},
	} {
		got := fix.run(t, args...)
		assertStatus(t, got, cli.ExitUsage)
		assertContains(t, got.stderr, " is only for Gentoo")
	}
}

func TestDebianIgnoresTheSettingsOfGentoo(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "mount: false\nbinary: "+onlyMode+"\nclients: a b\nsync: false\n"+
		"hooks:\n  before_clients: /bin/true\n  before_sync: /bin/true\nhealthchecks:\n  webapps: "+pingURL+"\n"+
		"environment:\n  EMERGE_OPTS: -v\n")

	got := fix.run(t, "--help")
	assertStatus(t, got, cli.ExitOK)

	for _, name := range []string{
		"binary", "before_clients of the hooks", "clients", "EMERGE_OPTS of the environment", "mount",
		"webapps of the healthchecks",
	} {
		assertContains(t, got.stderr, "etc/glus/glus.yml: "+name+" is only for Gentoo, and is ignored")
	}

	assertLacks(t, got.stderr, "sync is only", "before_sync of the hooks")
	assertContains(t, got.stdout, "APT OPTIONS:", "(default: false)", `GLUS_BEFORE_SYNC: "/bin/true"`)
	assertLacks(t, got.stdout, "--world", "GLUS_BEFORE_CLIENTS", "PORTAGE_TMPDIR")
}

func TestDebianDescribesTheCommandsOfApt(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")

	for command, about := range map[string]string{
		syncCommand: "Update apt's package lists", cleanCommand: "keeping their configuration files",
		maintainCommand: "configure what dpkg left",
	} {
		fix.command = command

		got := fix.run(t, "--help")
		assertStatus(t, got, cli.ExitOK)
		assertContains(t, got.stdout, about)
		assertLacks(t, got.stdout, "--mount", "--binary", "Portage")
	}
}

func TestDebianCleanRemovesNoNamedPackage(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")
	fix.command = cleanCommand

	got := fix.run(t, "app-misc/old")
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus clean removes the packages it names only on Gentoo")
}

func TestDebianMaintainTakesNoFreeSpace(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")
	fix.command = maintainCommand

	got := fix.run(t, "--help")
	assertStatus(t, got, cli.ExitOK)
	assertLacks(t, got.stdout, "--min-free-gb")

	assertStatus(t, fix.run(t, colorOff, quietFlag, "--min-free-gb", "1"), cli.ExitUsage)
}

// aptCall is how the runs call apt-get, before its arguments.
const aptCall = aptGetFn + " -q -o DPkg::Lock::Timeout=600 "

func TestDebianSyncUpdatesThePackageLists(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "hooks:\n  before_sync: "+hookFn+" before\n  after_sync: "+hookFn+" after\n")
	fix.command = syncCommand
	fix.fake(t, hookFn)
	fix.behave(t, aptGetFn, `env >>"$FAKES/environment"`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), cli.ExitOK)

	want := []string{hookFn + " before", aptCall + "update", hookFn + " after"}
	if got := fix.calls(t, aptGetFn, hookFn, emergeFn, "emaint"); !slices.Equal(got, want) {
		t.Fatalf("calls = %q; want %q", got, want)
	}

	assertContains(t, fix.read(t, "environment"), "DEBIAN_FRONTEND=noninteractive\n", "UCF_FORCE_CONFFOLD=1\n",
		"NEEDRESTART_MODE=l\n")
}

func TestDebianSyncTriesAgainAfterAFailure(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "fetch_attempts: 3\n")
	fix.command = syncCommand
	// The mirror answers the second time.
	fix.behave(t, aptGetFn, `[ -e "$FAKES/answered" ] && exit 0; : >"$FAKES/answered"
echo "E: Some index files failed to download."; exit 100`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), cli.ExitOK)

	if got := fix.calls(t, aptGetFn); len(got) != 2 {
		t.Fatalf("apt-get ran %q; want twice", got)
	}
}

// apt-get update exits 0 when a mirror does not answer, as it keeps the lists it had: the sync fails and tries again.
func TestDebianSyncFailsWhenTheListsCannotBeDownloaded(t *testing.T) {
	t.Parallel()

	const failed = "W: Failed to fetch http://deb.debian.org/debian/dists/trixie/InRelease  Temporary failure\n" +
		"W: Some index files failed to download. They have been ignored, or old ones used instead.\n"

	for _, test := range []struct {
		behaviour string
		status    int
	}{
		{behaviour: `printf '%s' "$OUTPUT"`, status: 100},
		// The mirror answers the second time.
		{behaviour: `[ -e "$FAKES/answered" ] && exit 0; : >"$FAKES/answered"; printf '%s' "$OUTPUT"`, status: 0},
	} {
		fix := newDebianFixture(t, "fetch_attempts: 2\n")
		fix.command = syncCommand
		fix.behave(t, aptGetFn, test.behaviour)
		fix.setenv("OUTPUT", failed)

		got := fix.run(t, colorOff, quietFlag)
		assertStatus(t, got, test.status)

		if calls := fix.calls(t, aptGetFn); len(calls) != 2 {
			t.Errorf("apt-get ran %q; want twice", calls)
		}

		if test.status != 0 {
			assertContains(t, got.stdout, "  apt-get: could not download the package lists\n    W: Failed to fetch")
		}
	}
}

func TestDebianCleanRemovesUnusedPackagesAndArchives(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args []string
		want []string
	}{
		{args: nil, want: []string{aptCall + "-y autoremove", aptCall + "clean"}},
		{args: []string{pretendFlag}, want: []string{aptCall + "-s autoremove"}},
	} {
		fix := newDebianFixture(t, "")
		fix.command = cleanCommand

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), cli.ExitOK)

		if got := fix.calls(t, aptGetFn, emergeFn, glusFn); !slices.Equal(got, test.want) {
			t.Errorf("glus clean %q ran %q; want %q", test.args, got, test.want)
		}
	}
}

func TestDebianCleanWaitsForTheLockOfDpkg(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		output string
		calls  int
		status int
	}{
		// unattended-upgrades holds the lock the first time.
		{output: "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812", calls: 3, status: 0},
		// A failure that waiting does not mend is not tried again.
		{output: "E: Unmet dependencies.", calls: 1, status: 100},
	} {
		fix := newDebianFixture(t, "")
		fix.command = cleanCommand
		fix.behave(t, aptGetFn, `[ -e "$FAKES/held" ] && exit 0; : >"$FAKES/held"; echo '`+test.output+`'; exit 100`)

		assertStatus(t, fix.run(t, colorOff, quietFlag), test.status)

		if got := fix.calls(t, aptGetFn); len(got) != test.calls {
			t.Errorf("after %q, apt-get ran %q; want %d calls", test.output, got, test.calls)
		}
	}
}

func TestDebianUpdateUpgradesWithApt(t *testing.T) {
	t.Parallel()

	const (
		upgrade = aptCall + "-y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold "
		dpkg    = dpkgFn + " --force-confdef --force-confold --configure -a"
	)

	for _, test := range []struct {
		conf string
		args []string
		want []string
	}{
		{
			conf: "", args: nil,
			want: []string{aptCall + "update", dpkg, upgrade + "dist-upgrade", aptCall + "check"},
		},
		{
			conf: "clean: true\nqcheck: true\nhooks:\n  before_compile: " + hookFn + " before\n" +
				"  after_compile: " + hookFn + " after\n",
			args: []string{"--no-sync"},
			want: []string{
				hookFn + " before", dpkg, upgrade + "dist-upgrade", aptCall + "-y autoremove", aptCall + "check",
				glusFn + " qcheck", hookFn + " after", aptCall + "clean",
			},
		},
		{conf: "clean: true\n", args: []string{pretendFlag}, want: []string{
			dpkgFn + " --no-act --force-confdef --force-confold --configure -a", aptCall + "-s dist-upgrade",
			aptCall + "-s autoremove",
		}},
		{conf: "", args: []string{fetchFlag}, want: []string{aptCall + "update", aptCall + "-d -y dist-upgrade"}},
		{conf: "", args: []string{"--no-check"}, want: []string{aptCall + "update", dpkg, upgrade + "dist-upgrade"}},
		{
			conf: "", args: []string{packagesOnlyFlag, "openssl libssl3t64"},
			want: []string{upgrade + "install --only-upgrade -- openssl libssl3t64"},
		},
	} {
		fix := newDebianFixture(t, test.conf)
		fix.fake(t, hookFn)

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), cli.ExitOK)

		if got := fix.calls(t, aptGetFn, dpkgFn, hookFn, glusFn, emergeFn); !slices.Equal(got, test.want) {
			t.Errorf("glus update %q with %q ran %q; want %q", test.args, test.conf, got, test.want)
		}
	}
}

func TestDebianUpdateWaitsForTheLockOfDpkg(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")
	fix.behave(t, dpkgFn, `[ -e "$FAKES/held" ] && exit 0; : >"$FAKES/held"
echo 'dpkg: error: dpkg frontend lock was locked by <unknown> process with pid 19'; exit 2`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), cli.ExitOK)

	if got := fix.calls(t, dpkgFn); len(got) != 2 {
		t.Fatalf("dpkg ran %q; want twice", got)
	}
}

func TestDebianMaintainConfiguresAndChecks(t *testing.T) {
	t.Parallel()

	const configure = " --force-confdef --force-confold --configure -a"

	for _, test := range []struct {
		args []string
		want []string
	}{
		{
			args: nil,
			want: []string{hookFn + " before", dpkgFn + configure, aptCall + "check", glusFn + " qcheck", hookFn + " after"},
		},
		{args: []string{pretendFlag}, want: []string{dpkgFn + " --no-act" + configure}},
		{args: []string{"--no-check"}, want: []string{hookFn + " before", dpkgFn + configure, hookFn + " after"}},
	} {
		// clean is for glus update and glus clean: glus maintain removes nothing.
		fix := newDebianFixture(t, "clean: true\nqcheck: true\nhooks:\n  before_compile: "+hookFn+" before\n"+
			"  after_compile: "+hookFn+" after\n")
		fix.command = maintainCommand
		fix.fake(t, hookFn)

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), cli.ExitOK)

		if got := fix.calls(t, aptGetFn, dpkgFn, hookFn, glusFn, emergeFn); !slices.Equal(got, test.want) {
			t.Errorf("glus maintain %q ran %q; want %q", test.args, got, test.want)
		}
	}
}

func TestDebianSummaryTellsTheRebootThatPackagesAsk(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		files map[string]string
		want  []string
		lacks []string
	}{
		{
			files: map[string]string{
				"run/reboot-required":      "*** System restart required ***\n",
				"run/reboot-required.pkgs": "libc6\nlinux-image-6.12.10-amd64\nlibc6\n",
			},
			want: []string{
				"\nReboot required by the packages libc6, linux-image-6.12.10-amd64\n",
				"Reboot pending: the kernel 6.12.9-gentoo runs",
			},
			lacks: nil,
		},
		{
			files: map[string]string{"run/reboot-required": ""},
			want:  []string{"\nReboot required, as /run/reboot-required tells\n"},
			lacks: nil,
		},
		{
			// The kernel of the host is not the container's to install or reboot into.
			files: map[string]string{"run/systemd/container": "lxc\n"},
			want:  []string{"Services that run replaced files, to restart: nginx"},
			lacks: []string{"Reboot pending", "Reboot required", "modules of the running kernel"},
		},
	} {
		fix := staleFixture(t, updateCommand)
		fix.sys.release = distro.Parse("ID=ubuntu\nVERSION_ID=\"24.04\"\n")

		for name, content := range test.files {
			fix.write(t, filepath.Join("root", name), content)
		}

		got := fix.run(t, colorOff, quietFlag, "--no-sync")
		assertStatus(t, got, cli.ExitOK)
		assertContains(t, got.stdout, test.want...)
		assertLacks(t, got.stdout, test.lacks...)
	}
}

func TestDebianUpgradeWaitsForFreeSpace(t *testing.T) {
	t.Parallel()

	const (
		boot   = "boot"
		kernel = boot + "/vmlinuz-6.12.10-amd64"
	)

	for _, test := range []struct {
		files map[string]string
		low   string
		want  string
		free  float64
	}{
		{
			files: nil, low: "var/cache/apt/archives", free: 1.5 * gib,
			want: "Not enough free space for the upgrade, which min_free_gb wants 2 GiB free: ROOT/var/cache/apt/archives " +
				"(archives): 1.5 GiB\n",
		},
		{
			files: map[string]string{kernel: strings.Repeat("k", 2<<20), "boot/initrd.img-6.12.10-amd64": "i"},
			low:   boot, free: mib,
			want: "Not enough free space in ROOT/boot for a new kernel: 1 MiB free, and the kernel 6.12.10-amd64 takes 2 MiB\n",
		},
		{
			// A container has no /boot of its own.
			files: map[string]string{kernel: strings.Repeat("k", 2<<20), "run/systemd/container": "lxc\n"},
			low:   boot, want: "", free: mib,
		},
	} {
		fix := newDebianFixture(t, "")
		fix.sys.root = filepath.Join(fix.dir, "root")
		fix.write(t, "root/var/cache/apt/archives/lock", "")

		for name, content := range test.files {
			fix.write(t, filepath.Join("root", name), content)
		}

		fix.sys.freeSpace = func(path string) (float64, error) {
			if path == filepath.Join(fix.sys.root, test.low) {
				return test.free, nil
			}

			return 100 * gib, nil
		}

		got := fix.run(t, colorOff, quietFlag, "--no-sync")
		if test.want == "" {
			assertStatus(t, got, cli.ExitOK)

			continue
		}

		assertStatus(t, got, refused)
		assertContains(t, got.stderr, strings.ReplaceAll(test.want, "ROOT", fix.sys.root))

		if calls := fix.calls(t, aptGetFn); len(calls) != 0 {
			t.Errorf("apt-get ran %q without the space for the upgrade", calls)
		}
	}
}

func TestDebianSummaryTellsWhyAptFailed(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		output string
		want   string
	}{
		{
			output: "Setting up hello (2.10-5) ...\n" +
				"dpkg: error processing package hello (--configure):\n" +
				" installed hello package post-installation script subprocess returned error exit status 1\n" +
				"Errors were encountered while processing:\n hello\n" +
				"E: Sub-process /usr/bin/dpkg returned an error code (1)\n",
			want: "Failures (the logs of the commands tell the rest):\n  apt-get: exit status 100\n" +
				"    dpkg: error processing package hello (--configure):\n" +
				"    installed hello package post-installation script subprocess returned error exit status 1\n" +
				"    E: Sub-process /usr/bin/dpkg returned an error code (1)\n",
		},
		{
			output: "E: You don't have enough free space in /var/cache/apt/archives/.\n",
			want: "  apt-get: out of disk space\n" +
				"    E: You don't have enough free space in /var/cache/apt/archives/.\n",
		},
	} {
		fix := newDebianFixture(t, "")
		fix.behave(t, aptGetFn, `case "$*" in *dist-upgrade*) printf '%s' "$OUTPUT"; exit 100;; esac`)
		fix.setenv("OUTPUT", test.output)

		got := fix.run(t, colorOff, quietFlag, "--no-sync")
		assertStatus(t, got, 100)
		assertContains(t, got.stdout, test.want)
	}
}

// debianDoctorFixture is an Ubuntu 18.04 system past its support: openssl has a security upgrade, hello was left
// unpacked, nano is held, and apt keeps it back with vim, oldpkg was removed with its configuration kept, and
// unattended-upgrades is enabled.
func debianDoctorFixture(t *testing.T) *fixture {
	t.Helper()

	fix := newDebianFixture(t, "")
	fix.sys.release = distro.Parse("ID=ubuntu\nVERSION_ID=\"18.04\"\nVERSION_CODENAME=bionic\n" +
		"PRETTY_NAME=\"Ubuntu 18.04.6 LTS\"\n")
	fix.sys.root = filepath.Join(fix.dir, "root")
	root := fix.sys.root

	fix.write(t, "root/usr/share/distro-info/ubuntu.csv",
		"version,codename,series,created,release,eol,eol-server,eol-esm\n"+
			"18.04 LTS,Bionic Beaver,bionic,2017-10-19,2018-04-26,2023-05-31,2023-05-31,2099-04-26\n")
	fix.write(t, "root/var/lib/apt/lists/archive.ubuntu.com_ubuntu_dists_bionic_InRelease", "")
	fix.write(t, "root/proc/sys/kernel/osrelease", "4.15.0-213-generic\n")
	fix.write(t, "root/boot/vmlinuz-4.15.0-213-generic", "")
	fix.write(t, "root/run/reboot-required", "")
	// What dpkg unpacked for hello, which it has not configured, is not an update to review.
	fix.write(t, "root/etc/ssh/sshd_config.ucf-dist", "Port 22\n")
	fix.write(t, "root/etc/hello.conf.dpkg-new", "hello\n")

	hello := dpkgtest.New("hello", "2.10-1build3")
	hello.Status = "install ok unpacked"
	nano := dpkgtest.New("nano", "2.9.3-2")
	nano.Status = "hold ok installed"
	removed := dpkgtest.New("oldpkg", "1.0-1")
	removed.Status = "deinstall ok config-files"

	for _, pkg := range []dpkgtest.Package{
		dpkgtest.New("openssl", "1.1.1-1ubuntu2.1~18.04.23"), hello, nano, removed,
		dpkgtest.New("unattended-upgrades", "1.1ubuntu1.18.04.14"),
	} {
		dpkgtest.Install(t, root, pkg)
	}

	fix.behave(t, aptGetFn, `printf '%s\n' \
'Inst openssl [1.1.1-1ubuntu2.1~18.04.23] (1.1.1-1ubuntu2.1~18.04.24 Ubuntu:18.04/bionic-security [amd64])' \
'Inst newlib (2.0-1 Ubuntu:18.04/bionic-updates [amd64])' 'Remv oldlib [1.0-1]' \
'Conf openssl (1.1.1-1ubuntu2.1~18.04.24 Ubuntu:18.04/bionic-security [amd64])' \
'The following packages have been kept back:' '  nano vim'`)
	fix.behave(t, aptConfigFn, `echo "ENABLED='1'"`)

	return fix
}

func TestDebianDoctorChecksAptAndDpkg(t *testing.T) {
	t.Parallel()

	fix := debianDoctorFixture(t)

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(
		t,
		got.stdout,
		"\n  attention  release: Ubuntu 18.04.6 LTS, past its support since 2023-05-31, but for the paid one until "+
			"2099-04-26; upgrade to a supported release\n",
		"\n  ok         lists: published ",
		", less than an hour ago\n",
		"\n  attention  upgrades: 2 packages to upgrade or install, 1 to remove, 1 kept back; glus update\n"+
			"               openssl: 1.1.1-1ubuntu2.1~18.04.23 → 1.1.1-1ubuntu2.1~18.04.24\n"+
			"               newlib: 2.0-1, new\n               oldlib: removed\n               vim: kept back\n",
		"\n  attention  security: 1 security upgrade waits; glus update\n"+
			"               openssl: 1.1.1-1ubuntu2.1~18.04.23 → 1.1.1-1ubuntu2.1~18.04.24\n",
		"\n  attention  unfinished: 1 package left unfinished by dpkg; glus maintain\n"+
			"               hello=2.10-1build3: unpacked\n",
		"\n  attention  etc-update: 1 file with updates pending; glus etc-update\n               /etc/ssh/sshd_config\n",
		"\n  ok         held: 1 package is held at its version; apt-mark unhold releases a package\n",
		"\n  ok         removed: 1 removed package keeps its configuration files; apt-get purge removes them\n"+
			"               oldpkg\n",
		"\n  ok         unattended-upgrades: enabled: it upgrades the system too, and glus update waits for its lock\n",
		"\n  attention  kernel: Reboot required, as /run/reboot-required tells; reboot\n",
	)
	assertLacks(t, got.stdout, "profile", "tree", "news", "eapi")

	if calls := fix.calls(t, aptGetFn); !slices.Equal(calls, []string{
		aptGetFn + " -s -q -o Debug::NoLocking=1 dist-upgrade",
	}) {
		t.Errorf("apt-get ran %q", calls)
	}
}

// The daily run of apt, which starts unattended-upgrades, ends at once with APT::Periodic::Enable at 0.
func TestDebianDoctorTellsWhenTheDailyRunOfAptIsOff(t *testing.T) {
	t.Parallel()

	fix := debianDoctorFixture(t)
	fix.behave(t, aptConfigFn, `shift
while [ $# -gt 0 ]; do
	case $2 in
	APT::Periodic::Enable) echo "$1='0'" ;;
	APT::Periodic::Unattended-Upgrade) echo "$1='1'" ;;
	esac
	shift 2
done`)

	assertContains(
		t,
		fix.doctor(t).stdout,
		"\n  ok         unattended-upgrades: not enabled: only glus update upgrades the system\n",
	)
}

func TestDebianDoctorCannotTellSupportFromInvalidDates(t *testing.T) {
	t.Parallel()

	fix := debianDoctorFixture(t)

	for _, column := range []string{"eol", "eol-server", "eol-lts", "eol-esm", "eol-elts"} {
		fix.write(t, "root/usr/share/distro-info/ubuntu.csv", "series,"+column+"\nbionic,2028-02-31\n")

		got := fix.doctor(t)
		assertStatus(t, got, cli.ExitFound)
		assertContains(t, got.stdout, "\n  unknown    release: ", column, "2028-02-31")
	}
}

func TestDebianDoctorInAContainer(t *testing.T) {
	t.Parallel()

	fix := debianDoctorFixture(t)
	fix.write(t, "root/run/systemd/container", "lxc\n")

	got := fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  attention  kernel: Reboot required, as /run/reboot-required tells; restart the container\n",
		"\n  skipped    boot: a container has no /boot of its own\n")
}
