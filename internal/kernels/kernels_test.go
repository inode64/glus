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

	releases := []string{"6.12.10-gentoo", "6.6.58-gentoo-r1", release, "6.6.58-gentoo", "7.0-rc1", "6.12.9-dist"}
	slices.SortFunc(releases, kernels.Compare)

	want := []string{"6.6.58-gentoo", "6.6.58-gentoo-r1", "6.12.9-dist", release, "6.12.10-gentoo", "7.0-rc1"}
	if !slices.Equal(releases, want) {
		t.Errorf("sorted %q, want %q", releases, want)
	}
}
