package bootfiles_test

import (
	"testing"

	"github.com/inode64/glus/internal/bootfiles"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestEntriesFindsTheDirectoryThatHoldsOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root := vdbtest.Root(t, dir)

	// The directory that bootctl install leaves empty holds none, and a file in its place cannot be read as one.
	vdbtest.Dir(t, dir, "/boot/loader/entries")

	if got, known := bootfiles.Entries(root, bootfiles.EntryDirs()...); got != "" || !known {
		t.Errorf("Entries() = %q, %t; want none", got, known)
	}

	vdbtest.File(t, dir, "/efi/EFI/Linux", "")

	if got, known := bootfiles.Entries(root, bootfiles.EntryDirs()...); got != "" || known {
		t.Errorf("Entries() = %q, %t with a file for a directory; want unknown", got, known)
	}

	vdbtest.File(t, dir, "/boot/efi/EFI/Linux/gentoo-6.12.9.efi", "")

	if got, _ := bootfiles.Entries(root, bootfiles.EntryDirs()...); got != "/boot/efi/EFI/Linux" {
		t.Errorf("Entries() = %q; want the directory of the unified kernel image", got)
	}
}
