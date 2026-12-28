package depclean_test

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/depclean"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	usedLib  = "/usr/lib64/libused.so.1"
	daemon   = "100 (daemon)"
	sum      = " 0123456789abcdef0123456789abcdef 1"
	usedCPV  = "app-misc/used-1"
	phpCPV   = "dev-lang/php-8.2.1"
	unitCPV  = "app-misc/unit-1"
	freeCPV  = "app-misc/free-1"
	initCPV  = "app-misc/service-1"
	initFile = "/etc/init.d/svc"
	release  = "6.12.50-gentoo"
	// kernelCPV holds the sources of the running kernel, which its build link names.
	kernelCPV = "sys-kernel/gentoo-sources-6.12.50"
	// moduleCPV holds a module of the running kernel, and one of an older kernel.
	moduleCPV = "x11-drivers/nvidia-drivers-580.1"
	// sourcesOf is why the sources of the running kernel stay.
	sourcesOf = "a file of the running kernel " + release + ": /usr/src/linux-" + release + "/Makefile"
)

// system is a merged-usr root where a process maps a library through /usr/lib64 that its package records below
// /lib64, with a service of OpenRC, a slot of PHP-FPM, a unit of systemd and a package that nothing uses.
func system(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", release+"\n")
	vdbtest.Link(t, dir, "/lib64", "usr/lib64")
	vdbtest.Dir(t, dir, "/usr/lib64")

	vdbtest.Install(t, dir, usedCPV, "0", "dir /lib64", "obj /lib64/libused.so.1"+sum,
		"obj /usr/bin/tool with space"+sum, "sym /usr/lib64/libused.so -> libused.so.1 1")
	vdbtest.Install(t, dir, initCPV, "0", "obj "+initFile+sum)
	vdbtest.Install(t, dir, phpCPV, "8.2", "obj /usr/lib64/php8.2/bin/php-fpm"+sum)
	vdbtest.Install(t, dir, unitCPV, "0", "obj /usr/lib/systemd/system/foo.service"+sum)
	vdbtest.Install(t, dir, freeCPV, "0", "obj /usr/share/free/data"+sum)
	vdbtest.Install(t, dir, kernelCPV, release, "obj /usr/src/linux-"+release+"/Makefile"+sum)
	vdbtest.Install(t, dir, moduleCPV, "0", "obj /lib/modules/"+release+"/video/nvidia.ko"+sum,
		"obj /lib/modules/6.1.0-old/video/nvidia.ko"+sum)
	vdbtest.File(t, dir, "/usr/src/linux-"+release+"/Makefile", "")
	vdbtest.Link(t, dir, "/usr/lib64/modules/"+release+"/build", "../../../src/linux-"+release)
	vdbtest.Link(t, dir, "/lib/modules", "../usr/lib64/modules")

	vdbtest.File(t, dir, "/proc/100/comm", "daemon\n")
	vdbtest.Link(t, dir, "/proc/100/exe", "/usr/sbin/daemon")
	vdbtest.File(t, dir, "/proc/100/maps",
		"7f0000000000-7f0000001000 r-xp 00000000 08:01 1234                       "+usedLib+"\n"+
			"7f0000002000-7f0000003000 r-xp 00000000 08:01 1235                       /usr/bin/tool with space (deleted)\n"+
			"7f0000004000-7f0000005000 rw-p 00000000 00:00 0                          [heap]\n")
	// A process that is gone by the time its files are read is skipped.
	vdbtest.Dir(t, dir, "/proc/200")

	vdbtest.File(t, dir, initFile, "")
	vdbtest.File(t, dir, "/etc/init.d/php-fpm", "")
	vdbtest.File(t, dir, "/usr/lib/systemd/system/foo.service", "")
	vdbtest.Link(t, dir, "/etc/runlevels/default/svc", "../../init.d/svc")
	vdbtest.Link(t, dir, "/etc/runlevels/default/php8.2", "../../init.d/php-fpm")
	vdbtest.Link(t, dir, "/etc/systemd/system/bar.service.upholds/foo.service",
		"../../../../usr/lib/systemd/system/foo.service")

	return dir
}

// gather runs Script on the root dir for the packages.
func gather(t *testing.T, dir string, packages ...string) depclean.System {
	t.Helper()
	cmd := collector(t, dir, packages...)

	var stderr strings.Builder

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil || stderr.String() != "" {
		t.Fatalf("the script failed: %v\n%s", err, stderr.String())
	}

	return depclean.Parse(string(out))
}

func TestIncompleteInventory(t *testing.T) {
	t.Parallel()
	dir := system(t)
	file := dir + "/var/db/pkg/" + usedCPV + "/CONTENTS"

	err := os.Remove(file)
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "obj /lib64/libused.so.1\n", "unsupported /etc/bad\n"} {
		if bad != "" {
			vdbtest.File(t, dir, "/var/db/pkg/"+usedCPV+"/CONTENTS", bad)
		}

		_, err = depclean.Local(dir, []string{usedCPV, freeCPV})
		if err == nil {
			t.Error("local collector accepted incomplete inventory")
		}

		out, err := collector(t, dir, usedCPV, freeCPV).CombinedOutput()
		if err == nil || !strings.Contains(string(out), usedCPV) {
			t.Errorf("incomplete inventory accepted or unidentified: %v", err)
		}
	}
}

func collector(t *testing.T, dir string, packages ...string) *exec.Cmd {
	t.Helper()

	cmd := exec.CommandContext( //nolint:gosec // The script under test, for the packages of the test.
		t.Context(), "sh", append([]string{"-c", depclean.Script, "sh"}, packages...)...,
	)
	cmd.Env = append(os.Environ(), "GLUS_ROOT="+dir, "GLUS_KERNEL="+release)

	return cmd
}

func TestBlockers(t *testing.T) {
	t.Parallel()

	dir := system(t)
	packages := []string{usedCPV, initCPV, phpCPV, unitCPV, freeCPV, kernelCPV, moduleCPV}
	got := gather(t, dir, slices.Concat(packages, []string{"app-misc/missing-1"})...).Blockers()

	local, err := depclean.Local(dir, packages)
	if err != nil || !maps.EqualFunc(got, local.Blockers(), slices.Equal) {
		t.Fatalf("local blockers %q, remote %q: %v", local.Blockers(), got, err)
	}

	want := map[string][]string{
		// The library is mapped through /usr/lib64, its real directory; the process is told once.
		usedCPV: {usedLib + " is used by " + daemon},
		initCPV: {"service svc in runlevel default"},
		phpCPV:  {"service php8.2 in runlevel default"},
		unitCPV: {"unit foo.service enabled"},
		// The sources, through the build link, and a module, through the real directory of /lib/modules.
		kernelCPV: {sourcesOf},
		moduleCPV: {"a file of the running kernel " + release + ": /usr/lib64/modules/" + release + "/video/nvidia.ko"},
	}

	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("blockers\n%q\nwant\n%q", got, want)
	}
}

func TestBlockersOfNothing(t *testing.T) {
	t.Parallel()

	if got := gather(t, system(t)).Blockers(); len(got) != 0 {
		t.Errorf("blockers %q; want none", got)
	}
}

func TestProcessesAreToldUpToThree(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	contents := make([]string, 0, 5)

	for _, pid := range []string{"1", "2", "3", "4", "5"} {
		lib := "/usr/lib64/lib" + pid + ".so"
		contents = append(contents, "obj "+lib+sum)

		vdbtest.File(t, dir, "/proc/"+pid+"/comm", "p"+pid+"\n")
		vdbtest.File(t, dir, "/proc/"+pid+"/maps", "0-1 r-xp 0 0:0 1 "+lib+"\n")
	}

	vdbtest.Install(t, dir, usedCPV, "0", contents...)

	got := gather(t, dir, usedCPV).Blockers()[usedCPV]
	if len(got) != 3 {
		t.Errorf("reasons %q; want three", got)
	}
}

func TestSelection(t *testing.T) {
	t.Parallel()

	output := "Calculating dependencies... done!\n" +
		"\x1b[32;01m>>>\x1b[0m These are the packages that would be unmerged:\n\n" +
		"All selected packages: \x1b[1m=app-misc/foo-1.2\x1b[0m =dev-libs/bar-3-r1 world\n\n" +
		"Number to remove:     2\n"

	if got := depclean.Selection(output); !slices.Equal(got, []string{"app-misc/foo-1.2", "dev-libs/bar-3-r1"}) {
		t.Errorf("selection %q", got)
	}

	if got := depclean.Selection("Nothing to remove.\n"); got != nil {
		t.Errorf("selection %q; want none", got)
	}
}

func TestPulledIn(t *testing.T) {
	t.Parallel()

	// As emerge --depclean --verbose writes them: a dependency, and a library among the warnings.
	output := "Calculating dependencies ... done!\n" +
		"  sys-block/parted-3.7 pulled in by:\n" +
		"    app-emulation/libvirt-12.0.0 requires >=sys-block/parted-1.8[device-mapper]\n" +
		"    \x1b[1msys-fs/udisks-2.11.1\x1b[0m requires >=sys-block/parted-3\n" +
		"\n" +
		" * Not removing dev-libs/old-1 because it provides libraries in use:\n" +
		" *   dev-libs/old-1 pulled in by:\n" +
		" *     app-misc/user-2 needs libold.so.1\n" +
		"\n>>> No packages selected for removal by depclean\n"

	got := depclean.PulledIn(output)
	want := map[string][]string{
		"sys-block/parted-3.7": {
			"app-emulation/libvirt-12.0.0 requires >=sys-block/parted-1.8[device-mapper]",
			"sys-fs/udisks-2.11.1 requires >=sys-block/parted-3",
		},
		"dev-libs/old-1": {"app-misc/user-2 needs libold.so.1"},
	}

	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("pulled in %q, want %q", got, want)
	}
}

func TestBlockersQuoteTheNameThatAProcessChose(t *testing.T) {
	t.Parallel()

	report := "F\t" + usedCPV + "\t" + usedLib + "\nU\t" + usedLib + "\t12 (\x1b[2Ja)\n"

	got := depclean.Parse(report).Blockers()
	want := map[string][]string{usedCPV: {usedLib + ` is used by $'12 (\x1b[2Ja)'`}}

	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("Blockers() = %q; want %q", got, want)
	}
}

// A process chooses its name and the path of its program: neither hides what it, or another one, uses.
func TestAProcessHidesNoUseOfAPackage(t *testing.T) {
	t.Parallel()

	const mapped = "7f0000000000-7f0000001000 r-xp 00000000 08:01 1234                       " + usedLib + "\n"

	for _, test := range []struct{ name, comm, exe, maps, user string }{
		{name: "a name with a tab", comm: "a\tb", exe: "/opt/a", maps: mapped, user: `$'10 (a\x09b)'`},
		{name: "a name that awk would read as an escape", comm: `a\tb`, exe: "/opt/a", maps: mapped, user: `10 (a\tb)`},
		{
			name: "a program with a line of its own", comm: "a", exe: "/tmp/a\n\t" + usedLib + "\t" + usedLib, maps: "",
			user: daemon,
		},
	} {
		dir := system(t)
		vdbtest.File(t, dir, "/proc/10/comm", test.comm+"\n")
		vdbtest.Link(t, dir, "/proc/10/exe", test.exe)
		vdbtest.File(t, dir, "/proc/10/maps", test.maps)

		want := usedLib + " is used by " + test.user

		if got := gather(t, dir, usedCPV).Blockers()[usedCPV]; !slices.Contains(got, want) {
			t.Errorf("%s: blockers %q; want %q", test.name, got, want)
		}
	}
}

// TestScriptRunsInOtherShells runs the script with the shells at hand that are stricter than bash, and with their
// own tools: BusyBox's sh takes its readlink and its awk.
func TestScriptRunsInOtherShells(t *testing.T) {
	t.Parallel()

	shells := [][]string{{"dash"}, {"busybox", "sh"}}
	ran := 0

	for _, shell := range shells {
		program, err := exec.LookPath(shell[0])
		if err != nil {
			continue
		}

		ran++

		args := slices.Concat(shell[1:], []string{"-c", depclean.Script, "sh", usedCPV, initCPV, kernelCPV})
		cmd := exec.CommandContext(t.Context(), program, args...) //nolint:gosec // A shell found in PATH.
		cmd.Env = append(os.Environ(), "GLUS_ROOT="+filepath.Clean(system(t)), "GLUS_KERNEL="+release)

		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", shell, err, out)
		}

		want := map[string][]string{
			usedCPV: {usedLib + " is used by " + daemon}, initCPV: {"service svc in runlevel default"},
			kernelCPV: {sourcesOf},
		}
		if got := depclean.Parse(string(out)).Blockers(); !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%s: blockers %q\n%s", shell, got, out)
		}
	}

	if ran == 0 {
		t.Skip("neither dash nor busybox to run the script with")
	}
}

// systemctl enable gives a display manager, whose unit has only an Alias=, a link in no directory of a target.
func TestAUnitEnabledByItsAliasIsUsed(t *testing.T) {
	t.Parallel()

	const (
		managerCPV = "gnome-base/gdm-50"
		unit       = "/usr/lib/systemd/system/gdm.service"
	)

	dir := system(t)
	vdbtest.Install(t, dir, managerCPV, "0", "obj "+unit+sum)
	vdbtest.File(t, dir, unit, "[Install]\nAlias=display-manager.service\n")
	vdbtest.Link(t, dir, "/etc/systemd/system/display-manager.service", unit)

	want := []string{"unit display-manager.service enabled"}

	local, err := depclean.Local(dir, []string{managerCPV})
	if err != nil {
		t.Fatal(err)
	}

	if got := local.Blockers()[managerCPV]; !slices.Equal(got, want) {
		t.Errorf("local blockers %q; want %q", got, want)
	}

	if got := gather(t, dir, managerCPV).Blockers()[managerCPV]; !slices.Equal(got, want) {
		t.Errorf("remote blockers %q; want %q", got, want)
	}
}
