package kernels_test

import (
	"slices"
	"testing"

	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const release = "6.12.9-gentoo"

func TestBootReleaseReadsTheNamesOfBoot(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"vmlinuz-" + release:                 release,
		"initramfs-" + release + ".img.old":  release,
		"kernel-genkernel-x86_64-" + release: release,
		"vmlinuz-" + release + ".efi":        release,
		"vmlinuz-" + release + "-old.efi":    release,
		"System.map-6.1.0-gentoo-dist":       "6.1.0-gentoo-dist",
		"initrd.img-6.6.1":                   "6.6.1",
		"vmlinuz":                            "",
		"vmlinuz-old":                        "",
		"grub":                               "",
	} {
		got, found := kernels.BootRelease(name)
		if got != want || found != (want != "") {
			t.Errorf("BootRelease(%q) = %q, %t; want %q", name, got, found, want)
		}
	}
}

func TestCompareOrdersTheReleases(t *testing.T) {
	t.Parallel()

	// A release candidate comes before the release, whose sources may have a revision too.
	releases := []string{
		"6.12.10-gentoo", "6.6.58-gentoo-r1", release, "6.6.58-gentoo", "7.0.0", "7.0.0-rc10", "7.0.0-rc2",
		"6.12.9-dist", "7.0.0-rc7-git-r1", "7.0.0-rc7+",
	}
	slices.SortFunc(releases, kernels.Compare)

	want := []string{
		"6.6.58-gentoo", "6.6.58-gentoo-r1", "6.12.9-dist", release, "6.12.10-gentoo", "7.0.0-rc2",
		"7.0.0-rc7+", "7.0.0-rc7-git-r1", "7.0.0-rc10", "7.0.0",
	}
	if !slices.Equal(releases, want) {
		t.Errorf("sorted %q, want %q", releases, want)
	}

	// Debian, Ubuntu and Proxmox raise the ABI after the version for each new build of it.
	for _, pair := range [][2]string{
		{"6.1.0-13-amd64", "6.1.0-15-amd64"},
		{"6.8.0-99-generic", "6.8.0-100-generic"},
		{"6.12.9+deb13-amd64", "6.12.48+deb13-amd64"},
		{"6.8.12-4-pve", "6.8.12-10-pve"},
	} {
		if kernels.CompareVersions(pair[0], pair[1]) >= 0 {
			t.Errorf("CompareVersions(%q, %q) >= 0; want the second newer", pair[0], pair[1])
		}
	}
}

// find lists the kernels of the system at dir by their releases.
func find(t *testing.T, dir string) map[string]kernels.Kernel {
	t.Helper()

	list, err := kernels.Find(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	found := map[string]kernels.Kernel{}
	for _, item := range list {
		found[item.Release] = item
	}

	return found
}

// Another directory of /lib/modules, as a copy that someone keeps, is no kernel, and neither is what a damaged source
// tree records as its release.
func TestFindTakesTheReleasesAlone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/lib/modules/"+release+"/modules.dep", "")
	vdbtest.File(t, dir, "/lib/modules/backup/"+release+"/modules.dep", "")
	vdbtest.File(t, dir, "/usr/src/linux-damaged/include/config/kernel.release", "-gentoo\n")

	found := find(t, dir)
	if _, kernel := found[release]; len(found) != 1 || !kernel {
		t.Errorf("kernels %+v, want %s alone", found, release)
	}
}

func TestFindFollowsTheLinksOfBootToTheirFiles(t *testing.T) {
	t.Parallel()

	const vmlinuz = "/boot/vmlinuz"

	dir := t.TempDir()
	vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
	vdbtest.File(t, dir, "/lib/modules/6.12.8-gentoo/modules.dep", "")
	vdbtest.Link(t, dir, "/boot/images/current", "../vmlinuz-"+release)
	vdbtest.Link(t, dir, vmlinuz, "images/current")
	// The images that these led to are gone: of a kernel with its modules yet, and of one with nothing.
	vdbtest.Link(t, dir, "/boot/vmlinuz.old", "vmlinuz-6.12.8-gentoo")
	vdbtest.Link(t, dir, "/boot/vmlinuz.older", "vmlinuz-7.1.0-gentoo")

	found := find(t, dir)
	if len(found) != 2 || !slices.Equal(found[release].Links, []string{vmlinuz}) ||
		len(found["6.12.8-gentoo"].Links) > 0 {
		t.Errorf("kernels %+v, want %s, which vmlinuz leads to, and the modules of 6.12.8-gentoo", found, release)
	}
}

func TestFindGivesATreeToEveryKernelBuiltFromIt(t *testing.T) {
	t.Parallel()

	const (
		older = "6.12.8-gentoo"
		tree  = "/usr/src/linux-6.12.8-gentoo"
	)

	// The tree was built again, for a release without modules, after those of the older one were installed.
	dir := t.TempDir()
	vdbtest.File(t, dir, "/boot/vmlinuz-"+release, "kernel")
	vdbtest.File(t, dir, tree+"/include/config/kernel.release", release+"\n")
	vdbtest.File(t, dir, "/lib/modules/"+older+"/modules.dep", "")
	vdbtest.Link(t, dir, "/lib/modules/"+older+"/build", tree)

	found := find(t, dir)
	if found[release].Sources != tree || found[older].Sources != tree {
		t.Errorf("kernels %+v, want both with the sources %s", found, tree)
	}
}
