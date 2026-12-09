package kernels_test

import (
	"slices"
	"testing"

	"github.com/inode64/glus/internal/kernels"
)

const release = "6.12.9-gentoo"

func TestBootReleaseReadsTheNamesOfBoot(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"vmlinuz-" + release:                 release,
		"initramfs-" + release + ".img.old":  release,
		"kernel-genkernel-x86_64-" + release: release,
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
		"6.12.9-dist", "7.0.0-rc7-git-r1",
	}
	slices.SortFunc(releases, kernels.Compare)

	want := []string{
		"6.6.58-gentoo", "6.6.58-gentoo-r1", "6.12.9-dist", release, "6.12.10-gentoo", "7.0.0-rc2",
		"7.0.0-rc7-git-r1", "7.0.0-rc10", "7.0.0",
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
