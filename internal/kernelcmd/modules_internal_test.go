package kernelcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// installDriver records a package that built kernel modules for the kernels of releases.
func installDriver(t *testing.T, dir string, releases ...string) {
	t.Helper()

	contents := make([]string, 0, len(releases))
	for _, release := range releases {
		contents = append(contents, "obj "+modules+release+"/extra/driver.ko 0123456789abcdef0123456789abcdef 1")
		vdbtest.File(t, dir, modules+release+"/extra/driver.ko", "")
	}

	vdbtest.Install(t, dir, "sys-kernel/driver-1", "0", contents...)
	vdbtest.File(t, dir, "/var/db/pkg/sys-kernel/driver-1/INHERITED", "linux-info linux-mod-r1\n")
}

func TestModulesTellAPackageWithoutTheModulesOfTheNewestKernel(t *testing.T) {
	t.Parallel()

	// Built for the running kernel, and not for 6.12.5-gentoo, which boots next.
	dir := newSystem(t)
	installDriver(t, dir, running)

	got := runKernel(t, dir, modulesAction)
	if got.status != cli.ExitFound || got.stdout != "=sys-kernel/driver-1: "+running+"; none for 6.12.5-gentoo, "+
		"the newest kernel\n1 package builds kernel modules; 1 without those of 6.12.5-gentoo: emerge "+
		"@module-rebuild\n" {
		t.Errorf("status %d, stdout %q, stderr %q", got.status, got.stdout, got.stderr)
	}
}

func TestModulesCompareWithTheNewestImage(t *testing.T) {
	t.Parallel()

	// The configuration and the initramfs that a removed kernel left boot nothing.
	dir := newSystem(t)
	installDriver(t, dir, newest, running)
	vdbtest.File(t, dir, "/boot/config-6.13.0-gentoo", "config")
	vdbtest.File(t, dir, "/boot/initramfs-6.13.0-gentoo.img", "initramfs")

	got := runKernel(t, dir, modulesAction)
	if got.status != cli.ExitOK || got.stdout != "=sys-kernel/driver-1: "+newest+", "+running+
		"\n1 package builds kernel modules\n" {
		t.Errorf("status %d, stdout %q, stderr %q", got.status, got.stdout, got.stderr)
	}
}

func TestModulesForTheNewestKernelWaitForTheReboot(t *testing.T) {
	t.Parallel()

	// Rebuilt for the kernel that boots next: the running one cannot load them until then.
	dir := newSystem(t)
	installDriver(t, dir, newest)

	got := runKernel(t, dir, modulesAction)
	if got.status != cli.ExitOK || !strings.HasPrefix(got.stdout,
		"=sys-kernel/driver-1: 6.12.5-gentoo; none for "+running+", which runs\n1 package builds kernel modules\n") {
		t.Errorf("status %d, stdout %q, stderr %q", got.status, got.stdout, got.stderr)
	}

	// Without such packages, there is nothing to build.
	got = runKernel(t, newSystem(t), modulesAction)
	if got.status != cli.ExitOK || got.stdout != "No package builds kernel modules\n" {
		t.Errorf("none: status %d, stdout %q", got.status, got.stdout)
	}
}

func TestModulesAreOnlyForGentoo(t *testing.T) {
	t.Parallel()

	got := runKernel(t, debianSystem(t), modulesAction)
	if got.status != cli.ExitUsage || got.stderr != "glus kernel: modules is only for Gentoo\n" {
		t.Errorf("status %d, stderr %q", got.status, got.stderr)
	}
}

func TestModulesWithoutBootTellTheNewestKernelWithModules(t *testing.T) {
	t.Parallel()

	// /boot is not mounted, and the sources of 6.12.5-gentoo have no modules: the newest kernel is the newest that
	// /lib/modules holds.
	dir := newSystem(t)
	installDriver(t, dir, running)

	for _, name := range []string{"/boot", modules + newest} {
		err := os.RemoveAll(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
	}

	got := runKernel(t, dir, modulesAction)
	if got.status != cli.ExitFound || got.stdout != "=sys-kernel/driver-1: "+running+"; none for 6.12.4-gentoo, "+
		"the newest kernel\n1 package builds kernel modules; 1 without those of 6.12.4-gentoo: emerge "+
		"@module-rebuild\n" {
		t.Errorf("status %d, stdout %q, stderr %q", got.status, got.stdout, got.stderr)
	}
}
