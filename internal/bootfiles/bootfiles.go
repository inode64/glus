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

// Entries are the paths of the entries that dirs hold in the tree at root, and what kept it from reading one of dirs.
// One that does not exist, or that bootctl left empty, holds none.
func Entries(root *fsroot.Root, dirs ...string) ([]string, error) {
	var (
		paths []string
		first error
	)

	for _, dir := range dirs {
		entries, err := root.ReadDir(dir)
		for _, entry := range entries {
			paths = append(paths, path.Join(dir, entry.Name()))
		}

		if first == nil && !errors.Is(err, fs.ErrNotExist) {
			first = err
		}
	}

	return paths, first
}

// Stubs are the paths of the kernels in the directories of the vendors of an EFI partition in the tree at root, and
// what kept it from reading one of them. installkernel puts there, as EFI/Gentoo/kernel-6.12.9-gentoo.efi, the kernels
// that the firmware boots without a boot loader, and GRUB puts itself there too.
func Stubs(root *fsroot.Root) ([]string, error) {
	vendors, first := Entries(root, "/efi/EFI", "/boot/efi/EFI", "/boot/EFI", "/boot/EFI/EFI")

	files, err := Entries(root, slices.DeleteFunc(vendors, func(name string) bool {
		// A file beside the directories of the vendors holds no kernel.
		info, statErr := root.Stat(name)

		return statErr == nil && !info.IsDir()
	})...)
	if first == nil {
		first = err
	}

	return slices.DeleteFunc(files, func(name string) bool { return !isStub(path.Base(name)) }), first
}

func isStub(name string) bool {
	return strings.HasSuffix(name, ".efi") && IsImage(name)
}
