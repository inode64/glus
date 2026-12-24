// Package bootfiles names what boots the kernels of a system: their images in /boot, and the entries and the unified
// kernel images that a boot loader finds by itself.
package bootfiles

import (
	"errors"
	"io/fs"
	"path"

	"github.com/inode64/glus/fsroot"
)

// Dir holds the images of the kernels.
const Dir = "/boot"

// ImagePrefixes start the names of the images in Dir, before the release of their kernel, as make install,
// installkernel and genkernel write them.
func ImagePrefixes() []string {
	return []string{"vmlinuz-", "vmlinux-", "kernel-", "bzImage-"}
}

// EntryDirs hold the kernels that kernel-install and systemd-boot install as entries of the boot loader, or as
// unified kernel images, whose names need not tell the release.
func EntryDirs() []string {
	return []string{
		"/boot/loader/entries", "/efi/loader/entries", "/boot/efi/loader/entries",
		"/boot/EFI/Linux", "/efi/EFI/Linux", "/boot/efi/EFI/Linux",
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
