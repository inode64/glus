package kernelcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// debianSystem is a Debian 13 that runs 6.12.9-amd64, of linux-image-6.12.9-amd64, with 6.12.8-amd64 of its
// package too, and 6.1.0-custom, which was built by hand.
func debianSystem(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	file := func(name, content string) { vdbtest.File(t, dir, name, content) }

	file("/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n")
	file("/proc/sys/kernel/osrelease", "6.12.9-amd64\n")
	file(mountInfo, "")
	file(grubConfig, "menu\n")

	for _, release := range []string{"6.12.9-amd64", "6.12.8-amd64", "6.1.0-custom"} {
		file("/boot/vmlinuz-"+release, "kernel")
		file("/boot/initrd.img-"+release, "initrd")
		file(modules+release+"/kernel/a.ko", "module")
	}

	for _, release := range []string{"6.12.9-amd64", "6.12.8-amd64"} {
		dpkgtest.Install(t, dir, dpkgtest.New("linux-image-"+release, release[:len("6.12.9")]+"-1"), "/boot",
			"/boot/vmlinuz-"+release, "/lib", "/lib/modules", modules+release, modules+release+"/kernel",
			modules+release+"/kernel/a.ko")
	}

	return dir
}

func TestCleanOnDebianLeavesThePackagedKernels(t *testing.T) {
	t.Parallel()

	dir := debianSystem(t)

	got := runKernel(t, dir, "clean", "--keep", "1")
	if got.status != cli.ExitOK || got.stderr != "" {
		t.Fatalf("status %d, stderr %q", got.status, got.stderr)
	}

	for _, want := range []string{
		"6.12.9-amd64: kept: running, among the 1 newest\n",
		"6.12.8-amd64: left to linux-image-6.12.8-amd64=6.12.8-1, whose files its modules hold\n",
		"Removed 6.1.0-custom:\n  /boot/initrd.img-6.1.0-custom (6)\n  /boot/vmlinuz-6.1.0-custom (6)\n" +
			"  /lib/modules/6.1.0-custom (6)\n",
		"\nRemoved 1 kernel, 18\nA package installed what was left: apt-get autoremove, which glus clean runs, " +
			"removes the kernels that apt no longer keeps\nUpdate the menu of the boot loader: update-grub\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("no %q in:\n%s", want, got.stdout)
		}
	}

	for name, kept := range map[string]bool{
		"/boot/vmlinuz-6.1.0-custom": false, "/lib/modules/6.1.0-custom": false,
		"/boot/vmlinuz-6.12.8-amd64": true, "/boot/initrd.img-6.12.8-amd64": true,
		"/lib/modules/6.12.8-amd64": true,
	} {
		_, err := os.Lstat(filepath.Join(dir, name))
		if (err == nil) != kept {
			t.Errorf("%s: kept %t, want %t", name, err == nil, kept)
		}
	}
}

func TestCleanOnProxmoxRefreshesTheBootPartitions(t *testing.T) {
	t.Parallel()

	dir := debianSystem(t)
	vdbtest.File(t, dir, proxmoxBootUUIDs, "1234-ABCD\n")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK ||
		!strings.HasSuffix(got.stdout, "\nUpdate the menu of the boot loader: proxmox-boot-tool refresh\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}
