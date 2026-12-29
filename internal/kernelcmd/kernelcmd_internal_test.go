package kernelcmd

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	modules   = "/lib/modules/"
	running   = "6.12.3-gentoo"
	newest    = "6.12.5-gentoo"
	previous  = "6.12.4-gentoo"
	mountInfo = "/proc/self/mountinfo"
	// The kernels of newSystem without an image in /boot: a package installed the sources of the first.
	withSources  = "5.15.0-gentoo"
	withoutImage = "5.10.0-gentoo"
)

type result struct {
	stdout, stderr string
	status         int
}

// newSystem is a system that runs 6.12.3-gentoo, with:
//   - 6.12.5-gentoo and 6.12.4-gentoo, the newest, built from the sources that gentoo-sources installed and from
//     a tree of its own;
//   - 6.6.1-gentoo, with its files of /boot, its modules and the tree it was built from, which nothing keeps;
//   - 6.6.0-gentoo, which vmlinuz.old leads to;
//   - 6.1.0-gentoo-dist, whose modules gentoo-kernel-bin installed;
//   - 5.15.0-gentoo, whose sources gentoo-sources installed;
//   - 5.10.0-gentoo, built from the tree of 6.12.4-gentoo.
func newSystem(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	file := func(name, content string) { vdbtest.File(t, dir, name, content) }

	file("/proc/sys/kernel/osrelease", running+"\n")
	file(mountInfo, "")
	file("/boot/grub/grub.cfg", "menu\n")

	for _, release := range []string{newest, previous, running, "6.6.1-gentoo", "6.1.0-gentoo-dist"} {
		file("/boot/vmlinuz-"+release, "kernel")
		file(modules+release+"/kernel/a.ko", "module")
	}

	file("/boot/vmlinuz-6.6.0-gentoo", "kernel")
	vdbtest.Link(t, dir, "/boot/vmlinuz.old", "vmlinuz-6.6.0-gentoo")
	file("/boot/System.map-6.6.1-gentoo", "map")
	file("/boot/initramfs-6.6.1-gentoo.img.old", "initramfs")
	file("/boot/config-5.15.0-gentoo", "config")
	file(modules+"5.15.0-gentoo/kernel/a.ko", "module")
	file(modules+"5.10.0-gentoo/kernel/a.ko", "module")

	for release, tree := range map[string]string{
		newest: "linux-6.12.5-gentoo", previous: "linux-6.12.4-gentoo",
		"6.6.1-gentoo": "linux-6.6.1-gentoo", withSources: "linux-5.15.0-gentoo",
		withoutImage: "linux-6.12.4-gentoo",
	} {
		file("/usr/src/"+tree+"/Makefile", "all:\n")
		vdbtest.Link(t, dir, modules+release+"/build", "/usr/src/"+tree)
	}

	vdbtest.Link(t, dir, "/usr/src/linux", "linux-6.12.5-gentoo")
	vdbtest.Install(t, dir, "sys-kernel/gentoo-sources-6.12.5", "6.12.5", "dir /usr/src/linux-6.12.5-gentoo",
		"obj /usr/src/linux-6.12.5-gentoo/Makefile 0 1")
	vdbtest.Install(t, dir, "sys-kernel/gentoo-sources-5.15.0", "5.15.0", "dir /usr/src/linux-5.15.0-gentoo",
		"obj /usr/src/linux-5.15.0-gentoo/Makefile 0 1")
	vdbtest.Install(t, dir, "sys-kernel/gentoo-kernel-bin-6.1.0", "6.1.0", "dir /lib/modules/6.1.0-gentoo-dist",
		"obj /lib/modules/6.1.0-gentoo-dist/kernel/a.ko 0 1")

	return dir
}

func runKernel(t *testing.T, dir string, args ...string) result {
	t.Helper()

	return runRemoving(t, dir, os.RemoveAll, args...)
}

// runRemoving runs glus kernel on the system at dir, with remove in place of os.RemoveAll.
func runRemoving(t *testing.T, dir string, remove func(string) error, args ...string) result {
	t.Helper()

	opts, err := parse(args)
	if err != nil {
		t.Fatal(err)
	}

	opts.root, opts.mountInfo, opts.remove = dir, filepath.Join(dir, mountInfo), remove

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), opts, &stdout, &stderr)

	return result{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

const listed = `6.12.5-gentoo: kept: among the 2 newest, eselect kernel selects its sources
  /boot/vmlinuz-6.12.5-gentoo (6)
  /lib/modules/6.12.5-gentoo (6)
  /usr/src/linux-6.12.5-gentoo (5), of sys-kernel/gentoo-sources-6.12.5
6.12.4-gentoo: kept: among the 2 newest
  /boot/vmlinuz-6.12.4-gentoo (6)
  /lib/modules/6.12.4-gentoo (6)
  /usr/src/linux-6.12.4-gentoo (5)
6.12.3-gentoo: kept: running
  /boot/vmlinuz-6.12.3-gentoo (6)
  /lib/modules/6.12.3-gentoo (6)
6.6.1-gentoo: clean removes it
  /boot/System.map-6.6.1-gentoo (3)
  /boot/initramfs-6.6.1-gentoo.img.old (9)
  /boot/vmlinuz-6.6.1-gentoo (6)
  /lib/modules/6.6.1-gentoo (6)
  /usr/src/linux-6.6.1-gentoo (5)
6.6.0-gentoo: kept: vmlinuz.old leads to it
  /boot/vmlinuz-6.6.0-gentoo (6)
6.1.0-gentoo-dist: left to sys-kernel/gentoo-kernel-bin-6.1.0, whose files its modules hold
  /boot/vmlinuz-6.1.0-gentoo-dist (6)
  /lib/modules/6.1.0-gentoo-dist (6), of sys-kernel/gentoo-kernel-bin-6.1.0
5.15.0-gentoo: clean removes it
  /boot/config-5.15.0-gentoo (6)
  /lib/modules/5.15.0-gentoo (6)
  /usr/src/linux-5.15.0-gentoo (5), of sys-kernel/gentoo-sources-5.15.0
5.10.0-gentoo: clean removes it
  /lib/modules/5.10.0-gentoo (6)
  /usr/src/linux-6.12.4-gentoo (5), which 6.12.4-gentoo uses as well
8 kernels; clean would remove 3 of them, 47
`

func TestListTellsTheKernelsAndWhatKeepsThem(t *testing.T) {
	t.Parallel()

	got := runKernel(t, newSystem(t), "list")
	if got.status != cli.ExitOK || got.stdout != listed || got.stderr != "" {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

// A link of /boot whose file is gone leads to no kernel.
func TestListTellsNoKernelOfADanglingLink(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)
	vdbtest.Link(t, dir, "/boot/vmlinuz", "vmlinuz-6.13.0-gentoo")

	got := runKernel(t, dir, "list")
	if got.status != cli.ExitOK || got.stdout != listed {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

func TestCleanRemovesTheKernelsThatNothingKeeps(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)

	pretended := runKernel(t, dir, "clean", "--pretend")
	if !strings.Contains(pretended.stdout, "Would remove 6.6.1-gentoo:\n") ||
		!strings.HasSuffix(pretended.stdout, "\nWould remove 3 kernels, 47\nA package installed what was left: "+
			"emerge --depclean removes it when nothing needs it, and emerge @module-rebuild builds external "+
			"modules for the selected kernel\n") {
		t.Errorf("pretend:\n%s", pretended.stdout)
	}

	_, err := os.Stat(filepath.Join(dir, "boot", "vmlinuz-6.6.1-gentoo"))
	if err != nil {
		t.Fatal("--pretend removed a kernel")
	}

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || got.stderr != "" {
		t.Fatalf("status %d, stderr %q", got.status, got.stderr)
	}

	for _, want := range []string{
		"6.12.5-gentoo: kept: among the 2 newest, eselect kernel selects its sources\n",
		"6.1.0-gentoo-dist: left to sys-kernel/gentoo-kernel-bin-6.1.0, whose files its modules hold\n",
		"Removed 6.6.1-gentoo:\n  /boot/System.map-6.6.1-gentoo (3)\n",
		"Removed 5.15.0-gentoo:\n  /boot/config-5.15.0-gentoo (6)\n  /lib/modules/5.15.0-gentoo (6)\n" +
			"  /usr/src/linux-5.15.0-gentoo (5), of sys-kernel/gentoo-sources-5.15.0: left\n",
		"  /usr/src/linux-6.12.4-gentoo (5), which 6.12.4-gentoo uses as well: left\n",
		"\nRemoved 3 kernels, 47\n",
		"\nUpdate the menu of the boot loader: grub-mkconfig -o /boot/grub/grub.cfg\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("no %q in:\n%s", want, got.stdout)
		}
	}

	for name, kept := range map[string]bool{
		"/boot/vmlinuz-6.6.1-gentoo": false, "/boot/System.map-6.6.1-gentoo": false,
		"/lib/modules/6.6.1-gentoo": false, "/usr/src/linux-6.6.1-gentoo": false, "/lib/modules/5.10.0-gentoo": false,
		"/boot/config-5.15.0-gentoo": false, "/usr/src/linux-5.15.0-gentoo": true, "/usr/src/linux-6.12.4-gentoo": true,
		"/boot/vmlinuz-6.6.0-gentoo": true, "/lib/modules/6.1.0-gentoo-dist": true,
		"/boot/vmlinuz-6.1.0-gentoo-dist": true, "/boot/vmlinuz-6.12.3-gentoo": true,
		"/lib/modules/6.12.4-gentoo": true,
	} {
		_, err := os.Lstat(filepath.Join(dir, name))
		if (err == nil) != kept {
			t.Errorf("%s: kept %t, want %t", name, err == nil, kept)
		}
	}

	again := runKernel(t, dir, "clean", "--keep", "3")
	if !strings.Contains(again.stdout, "\nNo kernel to remove\n") || strings.Contains(again.stdout, "grub-mkconfig") {
		t.Errorf("again:\n%s", again.stdout)
	}
}

// What is left of a kernel without its image boots nothing: it does not count among the newest, which are there to go
// back to.
func TestCleanKeepsTheNewestKernelsThatBoot(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", "6.12.5-gentoo\n")
	vdbtest.File(t, dir, "/boot/initramfs-6.13.0-gentoo.img", "initramfs")
	vdbtest.File(t, dir, "/boot/vmlinuz-6.13.1-gentoo.old", "kernel")
	vdbtest.File(t, dir, modules+"6.13.2-gentoo/extra/a.ko", "module")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || !strings.HasPrefix(got.stdout,
		"6.13.2-gentoo: kept: without its image in /boot, but newer than 6.12.4-gentoo\n") ||
		!strings.Contains(got.stdout, "\n6.12.4-gentoo: kept: among the 2 newest\nRemoved "+running+":\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}

	if !exists(t, dir, "/boot/vmlinuz-6.12.4-gentoo") || !exists(t, dir, modules+"6.13.2-gentoo") {
		t.Error("clean removed the kernel to go back to, or the modules of one that waits for its image")
	}
}

// Without images in /boot, as when the firmware boots them from elsewhere, every kernel counts.
func TestCleanCountsEveryKernelWithoutImages(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.Dir(t, dir, "/var/db/pkg")
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", running+"\n")

	for _, release := range []string{newest, previous, "6.12.2-gentoo"} {
		vdbtest.File(t, dir, modules+release+"/kernel/a.ko", "module")
	}

	for keep, want := range map[string]string{
		"2": "6.12.5-gentoo: kept: among the 2 newest\n6.12.4-gentoo: kept: among the 2 newest\n" +
			"Would remove 6.12.2-gentoo:\n  /lib/modules/6.12.2-gentoo (6)\nWould remove 1 kernel, 6\n",
		"9": "6.12.5-gentoo: kept: among the 9 newest\n6.12.4-gentoo: kept: among the 9 newest\n" +
			"6.12.2-gentoo: kept: among the 9 newest\nNo kernel to remove\n",
	} {
		got := runKernel(t, dir, "clean", "--pretend", "--keep", keep)
		if got.status != cli.ExitOK || got.stdout != want {
			t.Errorf("--keep %s: status %d, stderr %q, stdout:\n%s", keep, got.status, got.stderr, got.stdout)
		}
	}
}

func TestCleanKeepsTheSourcesOfAKeptKernel(t *testing.T) {
	t.Parallel()

	const (
		monolithic = "6.6.1-monolithic"
		tree       = "/usr/src/linux-5.4.0-gentoo"
		output     = tree + "/output"
	)

	// The running kernel, without modules, was the last built from the tree that the modules of 6.6.1-gentoo lead to;
	// and 6.12.5-gentoo was built with O= below the tree of 5.4.0-gentoo.
	dir := newSystem(t)
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", monolithic+"\n")
	vdbtest.File(t, dir, "/boot/vmlinuz-"+monolithic, "kernel")
	vdbtest.File(t, dir, sources+"/include/config/kernel.release", monolithic+"\n")
	vdbtest.File(t, dir, modules+"5.4.0-gentoo/kernel/a.ko", "module")
	vdbtest.Link(t, dir, modules+"5.4.0-gentoo/build", tree)
	vdbtest.File(t, dir, output+"/Makefile", "all:\n")

	link := filepath.Join(dir, modules, newest, "build")

	err := os.Remove(link)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, dir, modules+newest+"/build", output)

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || !exists(t, dir, sources) || !exists(t, dir, output) ||
		!strings.Contains(got.stdout, "  "+sources+" (22), which "+monolithic+" uses as well: left\n") ||
		!strings.Contains(got.stdout, "  "+tree+" (5), which "+newest+" uses as well: left\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}

	if exists(t, dir, modules+removed) || exists(t, dir, modules+"5.4.0-gentoo") {
		t.Error("clean left the modules of a kernel that nothing keeps")
	}
}

// The directory of a build with O= takes the sources from the tree that its source link leads to, which may have built
// an older kernel in place before.
func TestCleanKeepsTheTreeOfABuildElsewhere(t *testing.T) {
	t.Parallel()

	for _, output := range []string{"/usr/src/build", "/var/build/linux"} {
		dir := newSystem(t)
		vdbtest.File(t, dir, output+"/Makefile", "include "+sources+"/Makefile\n")
		vdbtest.Link(t, dir, output+"/source", sources)
		vdbtest.Link(t, dir, modules+running+"/build", output)

		got := runKernel(t, dir, "clean")
		if got.status != cli.ExitOK || !exists(t, dir, sources+"/Makefile") || exists(t, dir, modules+removed) ||
			!strings.Contains(got.stdout, "  "+sources+" (5), which "+running+" uses as well: left\n") {
			t.Errorf("%s: status %d, stderr %q, stdout:\n%s", output, got.status, got.stderr, got.stdout)
		}
	}
}

// An image copied by hand under the version alone is that of the kernel whose modules have no other: it stays with
// the running one, and a link to it keeps the modules.
func TestCleanKeepsTheImageNamedAfterTheVersionAlone(t *testing.T) {
	t.Parallel()

	const byHand = "/boot/kernel-"

	dir := newSystem(t)

	for _, release := range []string{running, removed, newest, previous} {
		err := os.Remove(filepath.Join(dir, "boot", "vmlinuz-"+release))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.File(t, dir, byHand+strings.TrimSuffix(release, "-gentoo"), "kernel")
	}

	vdbtest.Link(t, dir, "/boot/vmlinuz", "kernel-6.6.1")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || !exists(t, dir, byHand+"6.12.3") || !exists(t, dir, modules+running) ||
		!exists(t, dir, byHand+"6.6.1") || !exists(t, dir, modules+removed) || exists(t, dir, modules+withoutImage) ||
		!strings.Contains(got.stdout, previous+": kept: among the 2 newest\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

// Kernels that go may share a source tree, or have been built with O= in that of another: its room frees once.
func TestCleanCountsATreeOfSeveralKernelsOnce(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)

	// 5.10.0-gentoo was built from the tree of 6.12.4-gentoo, which goes with -k 1; and these, one newer and one older
	// than 6.6.1-gentoo, in directories of its tree.
	for _, release := range []string{"6.6.2-gentoo", "5.4.0-gentoo"} {
		vdbtest.File(t, dir, modules+release+"/kernel/a.ko", "module")
		vdbtest.File(t, dir, sources+"/"+release+"/Makefile", "all:\n")
		vdbtest.Link(t, dir, modules+release+"/build", sources+"/"+release)
	}

	got := runKernel(t, dir, "-k", "1", "list")
	if got.status != cli.ExitOK || !strings.HasSuffix(got.stdout, "; clean would remove 6 of them, 86\n") {
		t.Errorf("list: status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}

	for _, args := range [][]string{{"-k", "1", cleanAction, "-p"}, {"-k", "1", cleanAction}} {
		got = runKernel(t, dir, args...)
		if got.status != cli.ExitOK || !strings.Contains(got.stdout, "\nWould remove 6 kernels, 86\n") &&
			!strings.Contains(got.stdout, "\nRemoved 6 kernels, 86\n") {
			t.Errorf("%q: status %d, stderr %q, stdout:\n%s", args, got.status, got.stderr, got.stdout)
		}
	}

	if exists(t, dir, sources) || exists(t, dir, "/usr/src/linux-6.12.4-gentoo") {
		t.Error("clean left a tree that no kernel uses")
	}
}

// A directory of /lib/modules that is not named after a release, as a copy that someone keeps there, is no kernel.
func TestCleanLeavesADirectoryThatIsNoKernel(t *testing.T) {
	t.Parallel()

	const backup = modules + "backup"

	dir := newSystem(t)
	vdbtest.File(t, dir, backup+"/6.12.1-gentoo/kernel/a.ko", "module")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || strings.Contains(got.stdout, backup) || !exists(t, dir, backup) {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

// A kernel with a path that clean could not remove does not count as removed.
func TestCleanTellsTheKernelsThatItCouldNotRemove(t *testing.T) {
	t.Parallel()

	got := runRemoving(t, newSystem(t), func(name string) error {
		if strings.HasSuffix(name, "/usr/src/linux-6.6.1-gentoo") {
			return fs.ErrPermission
		}

		return os.RemoveAll(name)
	}, "clean")

	if got.status != exitFailed || got.stderr != "glus kernel: remove the kernel: permission denied\n" ||
		!strings.Contains(got.stdout, "\nRemoved 2 kernels, 42; 1 kernel not removed whole\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

// A kernel whose image stays, as in a /boot mounted read-only, still boots: it needs its modules.
func TestCleanLeavesTheModulesOfAnImageThatStays(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)

	got := runRemoving(t, dir, func(name string) error {
		if strings.HasSuffix(name, "/boot/vmlinuz-"+removed) {
			return fs.ErrPermission
		}

		return os.RemoveAll(name)
	}, "clean")

	if got.status != exitFailed || !strings.Contains(got.stdout, "\nRemoved "+removed+":\n"+
		"  /boot/System.map-"+removed+" (3)\n  /boot/initramfs-"+removed+".img.old (9)\n"+
		"  "+modules+removed+" (6): left\n  "+sources+" (5): left\n") ||
		!strings.Contains(got.stdout, "\nRemoved 2 kernels, 30; 1 kernel not removed whole\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}

	if !exists(t, dir, modules+removed) || !exists(t, dir, sources) {
		t.Error("clean removed the modules or the sources of a kernel that still boots")
	}
}

func TestAStoppedCleanLeavesTheOtherPaths(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)

	opts, err := parse([]string{cleanAction})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	opts.root, opts.mountInfo = dir, filepath.Join(dir, mountInfo)
	// Ctrl-C while the first path goes.
	opts.remove = func(name string) error {
		cancel()

		return os.RemoveAll(name)
	}

	var stdout, stderr bytes.Buffer

	status := run(ctx, opts, &stdout, &stderr)
	if status != cli.ExitIncomplete || stderr.String() != "glus kernel: remove the kernels: context canceled\n" ||
		!strings.Contains(stdout.String(), "\nRemoved 6.6.1-gentoo:\n  /boot/System.map-6.6.1-gentoo (3)\n"+
			"Removed 0 kernels, 3; 1 kernel not removed whole\n"+
			"Update the menu of the boot loader: grub-mkconfig -o /boot/grub/grub.cfg\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", status, stderr.String(), stdout.String())
	}

	for _, name := range []string{"/boot/vmlinuz-6.6.1-gentoo", modules + withSources, modules + withoutImage} {
		if !exists(t, dir, name) {
			t.Errorf("%s went after the run was stopped", name)
		}
	}
}

func TestCleanNeedsTheKernelsOfBoot(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)
	vdbtest.File(t, dir, "/etc/fstab", "/dev/sda1 /boot ext4 noauto,noatime 0 2\n")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitIncomplete || got.stderr != "glus kernel: fstab mounts /boot, which is not mounted: "+
		"mount /boot, so that its kernels count\n" {
		t.Errorf("status %d, stderr %q", got.status, got.stderr)
	}

	got = runKernel(t, dir, "list")
	if got.status != cli.ExitOK ||
		!strings.HasPrefix(got.stdout, "Note: /boot is not mounted: its kernels are not listed; mount /boot\n") {
		t.Errorf("list: %d\n%s", got.status, got.stdout)
	}

	vdbtest.File(t, dir, mountInfo, "30 1 8:1 / "+filepath.Join(dir, "boot")+" rw - ext4 /dev/sda1 rw\n")
	vdbtest.File(t, dir, "/boot/loader/entries/machine-6.12.5-gentoo.conf", "title Gentoo\n")

	got = runKernel(t, dir, "clean")
	if got.status != cli.ExitIncomplete || got.stderr != "glus kernel: /boot/loader/entries: kernels boot from "+
		"there, which clean does not tell: kernel-install removes them\n" {
		t.Errorf("status %d, stderr %q", got.status, got.stderr)
	}
}

func TestCleanKeepsTheModulesOfTheUnifiedImages(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", newest+"\n")
	vdbtest.File(t, dir, mountInfo, "")
	vdbtest.Install(t, dir, "sys-kernel/gentoo-sources-6.12.5", "6.12.5", "dir /usr/src/linux-6.12.5-gentoo")

	for _, release := range []string{newest, previous, running} {
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release+".efi", "kernel")
		vdbtest.File(t, dir, modules+release+"/kernel/a.ko", "module")
	}

	const want = `6.12.5-gentoo: kept: running, among the 2 newest
6.12.4-gentoo: kept: among the 2 newest
Would remove 6.12.3-gentoo:
  /boot/vmlinuz-6.12.3-gentoo.efi (6)
  /lib/modules/6.12.3-gentoo (6)
Would remove 1 kernel, 12
`

	got := runKernel(t, dir, "clean", "-p")
	if got.status != cli.ExitOK || got.stdout != want {
		t.Errorf("status %d, stderr %q, stdout:\n%s\nwant:\n%s", got.status, got.stderr, got.stdout, want)
	}
}

func TestCleanNeedsTheRunningKernel(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", "")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitIncomplete || got.stdout != "" || got.stderr != "glus kernel: /proc/sys/kernel/osrelease "+
		"does not tell the running kernel, which clean keeps\n" || !exists(t, dir, "/boot/vmlinuz-"+running) {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}

	got = runKernel(t, dir, "list")
	if got.status != cli.ExitOK ||
		!strings.HasPrefix(got.stdout, "Note: which kernel runs could not be told: clean removes none\n") {
		t.Errorf("list: %d\n%s", got.status, got.stdout)
	}
}

// The kernels of a git tree in a home, whose release ends in "+" past the tag of a release candidate: 7.0.0-rc6+ and
// 7.0.0-rc7+ counted as newer than 7.0.0-rc8, just installed, and clean removed it.
func TestCleanKeepsTheNewestCandidate(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)
	for _, release := range []string{"7.0.0-rc6+", "7.0.0-rc7+", "7.0.0-rc8"} {
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
		vdbtest.File(t, dir, modules+release+"/kernel/a.ko", "module")
	}

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || !exists(t, dir, "/boot/vmlinuz-7.0.0-rc8") ||
		!exists(t, dir, "/boot/vmlinuz-7.0.0-rc7+") || exists(t, dir, "/boot/vmlinuz-7.0.0-rc6+") {
		t.Errorf("status %d, stdout:\n%s", got.status, got.stdout)
	}
}

// The unified image of a kernel lies on the EFI partition: while that is not mounted, a kernel without an image in
// /boot may still boot, and needs its modules.
func TestCleanNeedsTheKernelsOfTheEFIPartition(t *testing.T) {
	t.Parallel()

	const note = "Note: /efi is not mounted"

	dir := newSystem(t)
	vdbtest.Dir(t, dir, "/efi")

	// Mounted only when asked, or when the system starts, which failed: clean removed the modules then.
	for _, mountOptions := range []string{"noauto,noatime", "umask=0077"} {
		vdbtest.File(t, dir, "/etc/fstab", "/dev/sda1 /efi vfat "+mountOptions+" 0 2\n")

		got := runKernel(t, dir, "clean")
		if got.status != cli.ExitIncomplete || got.stderr != "glus kernel: 5.15.0-gentoo has no image in /boot, "+
			"and /efi, which fstab mounts, is not mounted: mount it, so that the kernels that boot from it count\n" {
			t.Errorf("%s: status %d, stderr %q", mountOptions, got.status, got.stderr)
		}

		if !exists(t, dir, modules+withSources) {
			t.Error("clean removed the modules of a kernel that may boot from /efi")
		}
	}

	got := runKernel(t, dir, "list")
	if got.status != cli.ExitOK || !strings.HasPrefix(got.stdout, note) {
		t.Errorf("list: %d\n%s", got.status, got.stdout)
	}

	// Mounted, it holds no kernel, as that of GRUB.
	vdbtest.File(t, dir, mountInfo, "30 1 8:1 / "+filepath.Join(dir, "efi")+" rw - vfat /dev/sda1 rw\n")

	got = runKernel(t, dir, "list")
	if strings.Contains(got.stdout, note) {
		t.Errorf("list with /efi mounted:\n%s", got.stdout)
	}

	got = runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || !strings.Contains(got.stdout, "\nRemoved 3 kernels, 47\n") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

// A directory of the boot loader that cannot be read may hold the kernel that has no image in /boot, which alone
// matters: GRUB needs none of them.
func TestCleanNeedsToReadWhatBootsTheKernels(t *testing.T) {
	t.Parallel()

	const reason = "5.15.0-gentoo, without an image in /boot, may boot from elsewhere: readdir "

	for link, name := range map[string]string{
		"/efi/loader": "/efi/loader/entries", "/efi/EFI/Gentoo": "/efi/EFI/Gentoo",
	} {
		// A link that leads to itself cannot be read.
		dir := newSystem(t)
		vdbtest.Link(t, dir, link, filepath.Base(link))

		got := runKernel(t, dir, "clean")
		if got.status != cli.ExitIncomplete || !strings.HasPrefix(got.stderr, "glus kernel: "+reason+name+": ") ||
			!exists(t, dir, modules+withSources) {
			t.Errorf("%s: status %d, stderr %q, stdout:\n%s", name, got.status, got.stderr, got.stdout)
		}

		got = runKernel(t, dir, "list")
		if got.status != cli.ExitOK || !strings.HasPrefix(got.stdout, "Note: "+reason+name+": ") {
			t.Errorf("%s: list: %d\n%s", name, got.status, got.stdout)
		}

		for _, release := range []string{withSources, withoutImage} {
			vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
		}

		got = runKernel(t, dir, "clean")
		if got.status != cli.ExitOK || !strings.Contains(got.stdout, "\nRemoved 3 kernels, ") {
			t.Errorf("%s, with every image: status %d, stderr %q", name, got.status, got.stderr)
		}
	}
}

// The kernels that GRUB boots have their images in /boot: the EFI partition, which GRUB alone uses, may stay unmounted.
func TestCleanOfImagesInBootNeedsNoEFIPartition(t *testing.T) {
	t.Parallel()

	dir := newSystem(t)
	vdbtest.File(t, dir, "/etc/fstab", "/dev/sda1 /efi vfat noauto,noatime 0 2\n")

	for _, release := range []string{withSources, withoutImage} {
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
	}

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitOK || !strings.Contains(got.stdout, "\nRemoved 3 kernels, ") {
		t.Errorf("status %d, stderr %q, stdout:\n%s", got.status, got.stderr, got.stdout)
	}
}

// installkernel puts the kernels that the firmware boots as EFI stubs beside the loaders of the EFI partition.
func TestCleanLeavesTheKernelsThatTheFirmwareBoots(t *testing.T) {
	t.Parallel()

	const vendor = "/efi/EFI/Gentoo/"

	dir := newSystem(t)
	vdbtest.File(t, dir, vendor+"grubx64.efi", "GRUB")

	got := runKernel(t, dir, "clean", "-p")
	if got.status != cli.ExitOK {
		t.Errorf("with GRUB alone: status %d, stderr %q", got.status, got.stderr)
	}

	vdbtest.File(t, dir, vendor+"kernel-5.15.0-gentoo.efi", "kernel")

	got = runKernel(t, dir, "clean")
	if got.status != cli.ExitIncomplete || got.stderr != "glus kernel: /efi/EFI/Gentoo: kernels boot from there, "+
		"which clean does not tell: kernel-install removes them\n" {
		t.Errorf("status %d, stderr %q", got.status, got.stderr)
	}

	if !exists(t, dir, modules+withSources) {
		t.Error("clean removed the modules of a kernel that boots from /efi")
	}
}

// installkernel looks for the EFI partition on /boot/EFI before the other places.
func TestCleanFindsTheEFIPartitionOnBootEFI(t *testing.T) {
	t.Parallel()

	for _, image := range []string{
		"/boot/EFI/EFI/Gentoo/kernel-5.15.0-gentoo.efi", "/boot/EFI/EFI/Linux/gentoo-5.15.0-gentoo.efi",
	} {
		dir := newSystem(t)
		vdbtest.File(t, dir, image, "kernel")

		got := runKernel(t, dir, "clean")
		if got.status != cli.ExitIncomplete || !exists(t, dir, modules+withSources) {
			t.Errorf("%s: status %d, stderr %q", image, got.status, got.stderr)
		}
	}

	dir := newSystem(t)
	vdbtest.File(t, dir, "/etc/fstab", "/dev/sda1 /boot/EFI vfat noauto,noatime 0 2\n")
	vdbtest.Dir(t, dir, "/boot/EFI")

	got := runKernel(t, dir, "clean")
	if got.status != cli.ExitIncomplete || !exists(t, dir, modules+withSources) {
		t.Errorf("not mounted: status %d, stderr %q", got.status, got.stderr)
	}
}

func TestKernelArguments(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{}, {"prune"}, {"list", "clean"}, {"clean", "--keep", "0"}} {
		_, err := parse(args)
		if err == nil {
			t.Errorf("%q parsed", args)
		}
	}

	var stdout, stderr bytes.Buffer
	if status := Run(t.Context(), []string{"--help"}, &stdout, &stderr); status != cli.ExitOK ||
		!strings.HasPrefix(stdout.String(), "usage: glus kernel [options] list|clean|modules\n") {
		t.Errorf("--help: %d %q", status, stdout.String())
	}
}

// Trigger: /boot with the signatures that GRUB checks with check_signatures=enforce, as vmlinuz-6.12.5-gentoo.sig, or
// with a copy that someone keeps, as vmlinuz-6.12.5-gentoo.bak. Each counted as one more kernel among the newest, and
// clean removed the kernel before the newest, which is there to go back to.
func TestTheSignatureOfAnImageIsNoOtherKernel(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", newest+"\n")
	vdbtest.File(t, dir, mountInfo, "")
	vdbtest.Install(t, dir, "sys-apps/foo-1", "0")

	for _, release := range []string{newest, previous, removed} {
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release+".sig", "signature")
		vdbtest.File(t, dir, "/boot/initramfs-"+release+".img.sig", "signature")
		vdbtest.File(t, dir, modules+release+"/modules.dep", "")
	}

	vdbtest.File(t, dir, "/boot/vmlinuz-"+newest+".bak", "kernel")

	const want = `6.12.5-gentoo: kept: running, among the 2 newest
6.12.4-gentoo: kept: among the 2 newest
Would remove 6.6.1-gentoo:
  /boot/initramfs-6.6.1-gentoo.img.sig (9)
  /boot/vmlinuz-6.6.1-gentoo (6)
  /boot/vmlinuz-6.6.1-gentoo.sig (9)
  /lib/modules/6.6.1-gentoo (0)
Would remove 1 kernel, 24
`
	if got := runKernel(t, dir, "-p", "clean"); got.stdout != want || got.status != 0 {
		t.Errorf("clean -p = %d, %s\n%s\nwant:\n%s", got.status, got.stderr, got.stdout, want)
	}
}

// Trigger: the running kernel has no modules, and its release ends in a suffix, as LOCALVERSION=".custom" makes it.
func TestTheRunningKernelIsNoCompanionOfAnother(t *testing.T) {
	t.Parallel()

	const custom = "6.6.1-gentoo.custom"

	dir := t.TempDir()
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", custom+"\n")
	vdbtest.File(t, dir, mountInfo, "")
	vdbtest.Install(t, dir, "sys-apps/foo-1", "0")

	for _, release := range []string{newest, previous, custom, removed} {
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
	}

	// Its signature goes with it, and not with the one whose name is shorter.
	vdbtest.File(t, dir, "/boot/vmlinuz-"+custom+".sig", "signature")

	const want = `6.12.5-gentoo: kept: among the 2 newest
6.12.4-gentoo: kept: among the 2 newest
6.6.1-gentoo.custom: kept: running
Would remove 6.6.1-gentoo:
  /boot/vmlinuz-6.6.1-gentoo (6)
Would remove 1 kernel, 6
`
	if got := runKernel(t, dir, "-p", "clean"); got.stdout != want || got.status != 0 {
		t.Errorf("clean -p = %d, %s\n%s\nwant:\n%s", got.status, got.stderr, got.stdout, want)
	}
}

// Trigger: the rescue kernel that dracut keeps with dracut_rescue_image=yes, which boots when no other does. Its name
// begins with a number, 0, so clean took it for the oldest kernel and removed it. A copy of the modules named after its
// date was the newest kernel.
func TestTheRescueKernelStays(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", newest+"\n")
	vdbtest.File(t, dir, mountInfo, "")
	vdbtest.Install(t, dir, "sys-apps/foo-1", "0")

	for _, release := range []string{newest, previous, "0-rescue-0123456789abcdef0123456789abcdef"} {
		vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
		vdbtest.File(t, dir, "/boot/initramfs-"+release+".img", "initramfs")
	}

	vdbtest.File(t, dir, modules+"20261201-copy/modules.dep", "")

	const want = `6.12.5-gentoo: kept: running, among the 2 newest
6.12.4-gentoo: kept: among the 2 newest
No kernel to remove
`
	if got := runKernel(t, dir, "-p", "clean"); got.stdout != want || got.status != 0 {
		t.Errorf("clean -p = %d, %s\n%s\nwant:\n%s", got.status, got.stderr, got.stdout, want)
	}
}

// Trigger: the signature of the copy that installkernel keeps of a unified kernel image, vmlinuz-6.12.5-gentoo-old.efi,
// as vmlinuz-6.12.5-gentoo-old.efi.sig. It counted as one more kernel, newer than its own, and clean removed the
// kernel before the newest, which is there to go back to.
func TestTheSignatureOfTheCopyOfAUnifiedImageIsNoOtherKernel(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/proc/sys/kernel/osrelease", newest+"\n")
	vdbtest.File(t, dir, mountInfo, "")
	vdbtest.Install(t, dir, "sys-apps/foo-1", "0")

	for _, release := range []string{newest, previous} {
		for _, suffix := range []string{".efi", ".efi.sig", "-old.efi", "-old.efi.sig"} {
			vdbtest.File(t, dir, "/boot/vmlinuz-"+release+suffix, "kernel")
		}
	}

	const want = `6.12.5-gentoo: kept: running, among the 2 newest
6.12.4-gentoo: kept: among the 2 newest
No kernel to remove
`
	if got := runKernel(t, dir, "-p", "clean"); got.stdout != want || got.status != 0 {
		t.Errorf("clean -p = %d, %s\n%s\nwant:\n%s", got.status, got.stderr, got.stdout, want)
	}
}
