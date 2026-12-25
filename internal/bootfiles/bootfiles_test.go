package bootfiles_test

import (
	"slices"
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

	got, err := bootfiles.Entries(root, bootfiles.EntryDirs()...)
	if len(got) != 0 || err != nil {
		t.Errorf("Entries() = %q, %v; want none", got, err)
	}

	vdbtest.File(t, dir, "/efi/EFI/Linux", "")

	got, err = bootfiles.Entries(root, bootfiles.EntryDirs()...)
	if len(got) != 0 || err == nil {
		t.Errorf("Entries() = %q with a file for a directory; want an error", got)
	}

	const image = "/boot/efi/EFI/Linux/gentoo-6.12.9.efi"

	vdbtest.File(t, dir, image, "")

	got, err = bootfiles.Entries(root, bootfiles.EntryDirs()...)
	if !slices.Equal(got, []string{image}) || err == nil {
		t.Errorf("Entries() = %q, %v; want the unified kernel image and the error", got, err)
	}
}

func TestStubsFindsTheKernelsBesideTheLoaders(t *testing.T) {
	t.Parallel()

	const stub = "/efi/EFI/Gentoo/kernel-6.12.9-gentoo.efi"

	dir := t.TempDir()
	root := vdbtest.Root(t, dir)
	// A file beside the directories of the vendors is not one that cannot be read.
	vdbtest.File(t, dir, "/efi/EFI/kernel-6.12.9-gentoo.efi", "")
	vdbtest.File(t, dir, "/efi/EFI/Gentoo/grubx64.efi", "")
	vdbtest.File(t, dir, stub, "")

	got, err := bootfiles.Stubs(root)
	if !slices.Equal(got, []string{stub}) || err != nil {
		t.Errorf("Stubs() = %q, %v; want %s", got, err, stub)
	}

	vdbtest.Link(t, dir, "/efi/EFI/Debian", "Debian")

	got, err = bootfiles.Stubs(root)
	if !slices.Equal(got, []string{stub}) || err == nil {
		t.Errorf("Stubs() = %q, %v; want %s and the error of the link", got, err, stub)
	}
}
