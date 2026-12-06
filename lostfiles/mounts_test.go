package lostfiles_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/inode64/glus/lostfiles"
)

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
