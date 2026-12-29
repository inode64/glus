package updatecmd

import (
	"testing"

	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	newestKernel  = "6.12.10-gentoo"
	modulesFlag   = "--modules"
	driverModules = "/var/db/pkg/sys-kernel/driver-1/CONTENTS"
	driverAtom    = "=sys-kernel/driver-1"
)

// moduleSystem gives the root of fix a running kernel, 6.12.9-gentoo, and a newer one, each built from its sources,
// of which /usr/src/linux selects those of selected, and a driver that built its modules for the running kernel.
func moduleSystem(t *testing.T, fix *fixture, selected string) {
	t.Helper()

	root := fix.sys.root
	file := func(name, content string) { vdbtest.File(t, root, name, content) }

	file("/proc/sys/kernel/osrelease", healthyKernel+"\n")
	file("/boot/vmlinuz-"+healthyKernel, "")
	file("/boot/vmlinuz-"+newestKernel, "")

	for _, release := range []string{healthyKernel, newestKernel} {
		file("/usr/src/linux-"+release+"/Makefile", "")
		vdbtest.Link(t, root, "/lib/modules/"+release+"/build", "/usr/src/linux-"+release)
		file("/lib/modules/"+release+"/extra/driver.ko", "")
	}

	vdbtest.Link(t, root, "/usr/src/linux", "linux-"+selected)
	vdbtest.Install(t, root, "sys-kernel/driver-1", "0",
		"obj /lib/modules/"+healthyKernel+"/extra/driver.ko 0123456789abcdef0123456789abcdef 1")
	file("/var/db/pkg/sys-kernel/driver-1/INHERITED", "linux-info linux-mod-r1\n")
}

func TestModulesAreBuiltForTheNewestKernel(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	moduleSystem(t, fix, newestKernel)

	// From source, whatever the binary policy: a binary package holds the modules of another kernel.
	got := fix.run(t, planFlag, colorOff, noSec, modulesFlag, "--binary", "true")
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, planStep+"Rebuild kernel modules\n")
	assertLacks(t, got.stdout, "Optional package sets")

	assertContains(t, got.stdout, planCommand+emergePath(fix)+" -v -1 --keep-going --fail-clean y --ask=n --color n "+
		"--ignore-default-opts --usepkg=n --getbinpkg=n --with-bdeps=y -- "+driverAtom+" \n")

	// Built for the newest kernel, the driver needs nothing.
	vdbtest.File(t, fix.sys.root, driverModules,
		"obj /lib/modules/"+newestKernel+"/extra/driver.ko 0123456789abcdef0123456789abcdef 1\n")

	got = fix.run(t, planFlag, colorOff, noSec, modulesFlag)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "Skipped: Every package holds the kernel modules of "+newestKernel+"\n")
	assertLacks(t, got.stdout, driverAtom)
}

func TestModulesAreNotBuiltForAnotherKernel(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		selected, want string
		args           []string
	}{
		{newestKernel, "the binary-only policy prevents building them from source", []string{"--binary", onlyMode}},
		// The sources selected are those of the running kernel: the modules would be built for it.
		{healthyKernel, "/usr/src/linux selects other sources: eselect kernel set those of " + newestKernel, nil},
	} {
		fix := newFixture(t, "")
		moduleSystem(t, fix, test.selected)

		got := fix.run(t, append([]string{planFlag, colorOff, noSec, modulesFlag}, test.args...)...)
		assertStatus(t, got, 0)
		assertContains(t, got.stdout, planStep+"Rebuild kernel modules\n")
		assertContains(t, got.stderr, "[WARN] Packages lack the kernel modules of "+newestKernel+", and "+test.want)
		assertLacks(t, got.stdout, driverAtom)
	}
}
