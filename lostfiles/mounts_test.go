package lostfiles_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestFstabTellsWhatEachEntryMounts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	table := "# device point type options\nLABEL=boot /boot/ vfat noauto,noatime 0 2\n" +
		"/dev/vg/data /srv xfs noatime,nofail 0 0\n/dev/vg/swap none swap sw 0 0\n"
	vdbtest.File(t, dir, lostfiles.FstabFile, table)

	want := []lostfiles.FstabEntry{
		{Source: "LABEL=boot", Point: "/boot", Options: "noauto,noatime", OnDemand: true},
		{Source: "/dev/vg/data", Point: "/srv", Options: "noatime,nofail", OnDemand: false},
	}

	if got := lostfiles.Fstab(vdbtest.Root(t, dir)); !slices.Equal(got, want) {
		t.Errorf("Fstab() = %+v; want %+v", got, want)
	}

	if !want[1].Option("nofail") || want[1].Option("fail") || want[0].Option("nofail") {
		t.Errorf("Option(nofail) of %+v", want)
	}
}

func TestParseMountInfo(t *testing.T) {
	t.Parallel()

	table := "22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n" +
		"\n" +
		`40 22 0:50 /a\040dir /mnt/with\040space\134x rw master:2 propagate_from:1 - nfs4 srv:/a\040b rw` + "\n" +
		"41 22 0:51 / /auto rw,nosuid,noexec - autofs systemd-1 rw,fd=1\n"

	mounts, err := lostfiles.ParseMountInfo(strings.NewReader(table))
	if err != nil {
		t.Fatal(err)
	}

	want := []lostfiles.Mount{
		{Point: "/", FSType: "ext4", Source: "/dev/sda1", Root: "/", Device: "8:1", Options: "rw,relatime"},
		{
			Point: `/mnt/with space\x`, FSType: "nfs4", Source: "srv:/a b", Root: "/a dir", Device: "0:50",
			Options: "rw",
		},
		{Point: "/auto", FSType: "autofs", Source: "systemd-1", Root: "/", Device: "0:51", Options: "rw,nosuid,noexec"},
	}
	if len(mounts) != len(want) {
		t.Fatalf("ParseMountInfo() = %+v", mounts)
	}

	for position, mount := range mounts {
		if mount != want[position] {
			t.Fatalf("mount %d = %+v; want %+v", position, mount, want[position])
		}
	}

	// The options of the file system, after the separator, are not those of the mount.
	if !mounts[2].Option("noexec") || mounts[2].Option("fd=1") || mounts[0].Option("nosuid") || mounts[2].Option("") {
		t.Errorf("Option of %+v and %+v", mounts[0], mounts[2])
	}
}

func TestParseMountInfoReadsALongLine(t *testing.T) {
	t.Parallel()

	// The options of an overlay with many layers name every layer: the line passes 64 KiB.
	lower := strings.Repeat("/var/lib/containers/storage/overlay/l/ABCDEFGHIJKLMNOPQRSTUVWXYZ:", 1200)
	table := "22 1 8:1 / / rw - ext4 /dev/sda1 rw\n" +
		"31 22 0:41 / /var/lib/containers/m rw - overlay containers rw,lowerdir=" + lower + "\n" +
		"32 22 0:42 / /mnt/net rw - nfs4 server:/x rw\n"

	mounts, err := lostfiles.ParseMountInfo(strings.NewReader(table))
	if err != nil || len(mounts) != 3 || mounts[2].FSType != "nfs4" {
		t.Fatalf("ParseMountInfo of a line of %d bytes = %d mounts, %v", len(lower), len(mounts), err)
	}
}

func TestParseMountInfoRejectsMalformedLines(t *testing.T) {
	t.Parallel()

	for _, line := range []string{
		"1 2 3", "1 2 0:1 / /x rw shared:1 ext4 /dev/sda1 rw", `1 2 0:1 / /x\04 rw - ext4 a b`,
		`1 2 0:1 /\0 /x rw - ext4 a b`,
	} {
		_, err := lostfiles.ParseMountInfo(strings.NewReader(line + "\n"))
		if !errors.Is(err, lostfiles.ErrMountInfo) {
			t.Fatalf("ParseMountInfo(%q) error = %v; want ErrMountInfo", line, err)
		}
	}
}

func FuzzParseMountInfo(f *testing.F) {
	f.Add("22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n")
	f.Add(`40 22 0:50 / /mnt/a\040b rw - nfs4 srv:/x rw` + "\n")

	f.Fuzz(func(t *testing.T, table string) {
		mounts, err := lostfiles.ParseMountInfo(strings.NewReader(table))
		if err != nil {
			return
		}

		for _, mount := range mounts {
			if mount.FSType == "" || strings.ContainsAny(mount.FSType, " \t\n") {
				t.Fatalf("mount %+v from %q has no file system type", mount, table)
			}
		}
	})
}

// fstab(5): the options of an entry are optional.
func TestFstabReadsAnEntryWithoutOptions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, lostfiles.FstabFile, "/dev/sda2 / ext4 defaults 0 1\nLABEL=boot /boot vfat\n")

	root := vdbtest.Root(t, dir)

	entries, err := lostfiles.ReadFstab(root)
	if err != nil || len(entries) != 2 {
		t.Errorf("ReadFstab() = %+v, %v; want both entries", entries, err)
	}

	if listed := lostfiles.Fstab(root); len(listed) != 2 || listed[1].Point != "/boot" || listed[1].OnDemand {
		t.Errorf("Fstab() = %+v; want both entries", listed)
	}
}
