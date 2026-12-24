// Package bootfiles names what boots the kernels of a system: their images in /boot, and the entries and the unified
// kernel images that a boot loader finds by itself.
package bootfiles

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
)

// Dir holds the images of the kernels.
const Dir = "/boot"

// ImagePrefixes start the names of the images in Dir, before the release of their kernel, as make install,
// installkernel and genkernel write them.
func ImagePrefixes() []string {
	return []string{"vmlinuz-", "vmlinux-", "kernel-", "bzImage-"}
}

// IsImage tells whether the name of a file is that of the image of a kernel.
func IsImage(name string) bool {
	return slices.ContainsFunc(ImagePrefixes(), func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

// EntryDirs hold the kernels that kernel-install and systemd-boot install as entries of the boot loader, or as
// unified kernel images, whose names need not tell the release.
func EntryDirs() []string {
	return []string{
		"/boot/loader/entries", "/efi/loader/entries", "/boot/efi/loader/entries",
		"/boot/EFI/Linux", "/efi/EFI/Linux", "/boot/efi/EFI/Linux", "/boot/EFI/EFI/Linux",
	}
}

// Entries are the paths of the entries that dirs hold in the tree at root, and whether it could read every one of dirs.
// One that does not exist, or that bootctl left empty, holds none.
func Entries(root *fsroot.Root, dirs ...string) ([]string, bool) {
	var paths []string

	known := true

	for _, dir := range dirs {
		entries, err := root.ReadDir(dir)
		for _, entry := range entries {
			paths = append(paths, path.Join(dir, entry.Name()))
		}

		known = known && (err == nil || errors.Is(err, fs.ErrNotExist))
	}

	return paths, known
}

// Stubs are the paths of the kernels in the directories of the vendors of an EFI partition in the tree at root, but
// those that cannot be read. installkernel puts there, as EFI/Gentoo/kernel-6.12.9-gentoo.efi, the kernels that the
// firmware boots without a boot loader, and GRUB puts itself there too.
func Stubs(root *fsroot.Root) []string {
	var paths []string

	for _, partition := range []string{"/efi/EFI", "/boot/efi/EFI", "/boot/EFI", "/boot/EFI/EFI"} {
		vendors, err := root.ReadDir(partition)
		if err != nil {
			continue
		}

		for _, vendor := range vendors {
			dir := path.Join(partition, vendor.Name())

			files, err := root.ReadDir(dir)
			if err != nil {
				continue
			}

			for _, file := range files {
				if isStub(file.Name()) {
					paths = append(paths, path.Join(dir, file.Name()))
				}
			}
		}
	}

	return paths
}

func isStub(name string) bool {
	return strings.HasSuffix(name, ".efi") && IsImage(name)
}
