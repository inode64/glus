package fstab_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	tree     = "/usr/portage"
	profile  = tree + "/profiles/default/linux/amd64/23.0"
	packages = tree + "/packages"
)

// system is a root whose fstab is table, and a mount table that mounts the paths of mounted within it.
func system(t *testing.T, table string, mounted ...string) (*fsroot.Root, string) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/fstab", table)

	root := vdbtest.Root(t, dir)

	lines := make([]string, 0, 1+len(mounted))
	lines = append(lines, "22 1 0:21 / / rw - ext4 /dev/root rw\n")

	for position, point := range mounted {
		lines = append(lines, strconv.Itoa(30+position)+" 22 0:9 / "+root.Host(point)+" rw - nfs4 server:/x rw\n")
	}

	file := filepath.Join(t.TempDir(), "mountinfo")

	err := os.WriteFile(file, []byte(strings.Join(lines, "")), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	return root, file
}

func TestCheckTellsTheTreeThatIsNotMounted(t *testing.T) {
	t.Parallel()

	// The shared tree and its packages are mounted on demand; the root, a comment and swap name no tree.
	table := "# server:/usr/portage /usr/portage nfs noauto 0 0\n/dev/sda1 / ext4 noauto 0 1\n" +
		"/dev/sda2 none swap sw 0 0\nserver:/usr/portage/packages " + packages + " nfs noauto,ro 0 0\n" +
		"server:/usr/portage " + tree + "/ nfs rw,noauto,noatime 0 0\n"

	root, mountInfo := system(t, table)

	err := fstab.Check(root, mountInfo, "", "/etc/portage", profile, packages)
	if err == nil || !errors.Is(err, fstab.ErrNotMounted) || err.Error() != tree+" "+fstab.ErrNotMounted.Error() {
		t.Errorf("Check with %s not mounted = %v; want it named, the outermost", tree, err)
	}

	root, mountInfo = system(t, table, tree)

	err = fstab.Check(root, mountInfo, profile)
	if err != nil {
		t.Errorf("Check of %s, mounted = %v", profile, err)
	}

	err = fstab.Check(root, mountInfo, profile, packages)
	if err == nil || err.Error() != packages+" "+fstab.ErrNotMounted.Error() {
		t.Errorf("Check with %s not mounted = %v; want it named", packages, err)
	}
}

func TestCheckFollowsAMountPointThatIsALink(t *testing.T) {
	t.Parallel()

	repos := "/var/db/repos/gentoo"
	table := "server:/usr/portage " + tree + " nfs noauto 0 0\n"

	for _, mounted := range []bool{true, false} {
		// The tree as Portage names it, through the link of fstab's point, and once mounted as fstab names it.
		var mounts []string

		dirs := []string{repos + "/profiles"}
		if mounted {
			mounts = append(mounts, repos)
			dirs = append(dirs, profile)
		}

		root, mountInfo := system(t, table, mounts...)
		vdbtest.Dir(t, root.Dir(), repos)
		vdbtest.Link(t, root.Dir(), tree, repos)

		err := fstab.Check(root, mountInfo, dirs...)
		if mounted && err != nil || !mounted && (err == nil || err.Error() != tree+" "+fstab.ErrNotMounted.Error()) {
			t.Errorf("Check with %s mounted %t = %v", repos, mounted, err)
		}
	}
}

func TestCheckFollowsADirectoryThatLeadsToTheMountPoint(t *testing.T) {
	t.Parallel()

	// Portage names the tree through a link to fstab's point, which is not mounted until glus update mounts it.
	repos := "/var/db/repos/gentoo"

	for _, mounted := range []bool{true, false} {
		var mounts []string
		if mounted {
			mounts = append(mounts, tree)
		}

		root, mountInfo := system(t, "server:/usr/portage "+tree+" nfs noauto 0 0\n", mounts...)
		vdbtest.Dir(t, root.Dir(), tree)
		vdbtest.Link(t, root.Dir(), repos, tree)

		err := fstab.Check(root, mountInfo, repos+"/profiles")
		if mounted && err != nil || !mounted && (err == nil || err.Error() != tree+" "+fstab.ErrNotMounted.Error()) {
			t.Errorf("Check of %s, a link to %s mounted %t = %v", repos, tree, mounted, err)
		}
	}
}

func TestCheckLeavesWhatItCannotTell(t *testing.T) {
	t.Parallel()

	// An entry that the system mounts when it boots is not one that glus update mounts.
	root, mountInfo := system(t, "server:/usr/portage "+tree+" nfs defaults 0 0\n")

	err := fstab.Check(root, mountInfo, profile)
	if err != nil {
		t.Errorf("Check of an entry without noauto = %v", err)
	}

	root, _ = system(t, "server:/usr/portage "+tree+" nfs noauto 0 0\n")

	err = fstab.Check(root, filepath.Join(t.TempDir(), "missing"), profile)
	if err != nil {
		t.Errorf("Check without a mount table = %v", err)
	}

	empty := vdbtest.Root(t, t.TempDir())

	err = fstab.Check(empty, mountInfo, profile)
	if err != nil {
		t.Errorf("Check without fstab = %v", err)
	}
}
