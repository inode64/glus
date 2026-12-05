package lostfiles_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	leftover = "/usr/share/foo/leftover"
	bashPath = "/usr/bin/bash"
)

// lostInfo scans the fixture and returns the scanner and what it saw of each lost path.
func lostInfo(t *testing.T, cfg lostfiles.Config) (*lostfiles.Scanner, map[string]fs.FileInfo) {
	t.Helper()

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	seen := map[string]fs.FileInfo{}

	_, err = scanner.Scan(t.Context(), nil, func(event lostfiles.Event) error {
		if event.Kind == lostfiles.EventLost {
			seen[event.Path] = event.Info
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return scanner, seen
}

func exists(t *testing.T, root *fsroot.Root, name string) bool {
	t.Helper()

	_, err := root.Lstat(name)

	return err == nil
}

func TestRemoveDeletesLostPaths(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	for _, name := range []string{strayPath, leftover, "/usr/bin/dangling", fifoPath} {
		err := scanner.Remove(t.Context(), name, seen[name])
		if err != nil || exists(t, tree.root, name) {
			t.Errorf("Remove(%s) = %v; want it gone", name, err)
		}
	}

	// The link went, not what it pointed to; the recorded files next to the lost ones stay.
	for _, name := range []string{"/usr/share/foo/a b.txt", bashPath} {
		if !exists(t, tree.root, name) {
			t.Errorf("%s was removed", name)
		}
	}
}

func TestRemoveRefusesWhatIsNotLost(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	// A rule that covers a file below a lost directory leaves the directory lost, but not removable.
	cfg := tree.config(t)

	extra, err := rules.Parse("extra.conf", strings.NewReader(leftover+"/sub/two\n"))
	if err != nil {
		t.Fatal(err)
	}

	cfg.Rules = append(cfg.Rules, extra)
	scanner, seen := lostInfo(t, cfg)

	bash, err := tree.root.Lstat(bashPath)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		leftover:                      leftover + "/sub/two below it is expected by rule extra.conf:1",
		"/usr/src/linux-6.6.2-gentoo": "recorded by sys-kernel/gentoo-sources-6.6.2",
		bashPath:                      "recorded by app-shells/bash-5.2_p37",
		"/":                           "not a path below /",
		"/usr/bin/../bin/stray":       "not a path below /",
	} {
		info := seen[name]
		if info == nil {
			info = bash
		}

		err := scanner.Remove(t.Context(), name, info)
		if !errors.Is(err, lostfiles.ErrNotLost) || !strings.Contains(err.Error(), want) {
			t.Errorf("Remove(%s) = %v; want ErrNotLost with %q", name, err, want)
		}

		if name != "/usr/bin/../bin/stray" && !exists(t, tree.root, name) {
			t.Errorf("%s was removed", name)
		}
	}

	if !exists(t, tree.root, leftover+"/one") {
		t.Error("the refused directory lost a file")
	}
}

func TestRemoveRefusesMountsBelow(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	cfg := tree.config(t)

	// The tree on one file system, and another one mounted below the lost directory.
	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:22 / " + tree.root.Dir() + " rw - ext4 /dev/sdc1 rw\n" +
		"40 23 0:50 / " + tree.root.Dir() + leftover + "/sub rw - ext4 /dev/sdd1 rw\n"

	err := os.WriteFile(mountinfo, []byte(table), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	cfg.MountInfo = mountinfo
	scanner, seen := lostInfo(t, cfg)

	err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrNotLost) ||
		!strings.Contains(err.Error(), "/sub below it is on another file system") {
		t.Errorf("Remove() = %v; want the mount refused", err)
	}

	if !exists(t, tree.root, leftover+"/sub/two") {
		t.Error("the files below the mount were removed")
	}

	// A scan that enters mounts reports the mount point below a lost directory as lost too; it stays.
	cfg.CrossMounts, cfg.Expand = true, true
	scanner, seen = lostInfo(t, cfg)
	sub := leftover + "/sub"

	err = scanner.Remove(t.Context(), sub, seen[sub])
	if !errors.Is(err, lostfiles.ErrNotLost) || !strings.Contains(err.Error(), "it is a mount point") ||
		!exists(t, tree.root, sub+"/two") {
		t.Errorf("Remove(mount point) = %v; want it refused", err)
	}
}

func TestRemoveFindsTheMountsOfARootThroughALink(t *testing.T) {
	t.Parallel()

	// The mount table names the directory that the link leads to.
	tree := newFixture(t)
	link := filepath.Join(t.TempDir(), "root")

	err := os.Symlink(tree.root.Dir(), link)
	if err != nil {
		t.Fatal(err)
	}

	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"40 22 0:50 / " + tree.root.Dir() + leftover + "/sub rw - ext4 /dev/sdd1 rw\n"

	err = os.WriteFile(mountinfo, []byte(table), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	cfg := tree.config(t)
	cfg.MountInfo = mountinfo

	cfg.Root, err = fsroot.New(link)
	if err != nil {
		t.Fatal(err)
	}

	scanner, seen := lostInfo(t, cfg)

	err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrNotLost) || !exists(t, tree.root, leftover+"/sub/two") {
		t.Errorf("Remove() = %v; want the mount below it refused", err)
	}
}

func TestRemoveRefusesChanges(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))
	host := filepath.Join(tree.root.Dir(), "usr", "bin", "stray")

	// The same file, written since the scan.
	err := os.WriteFile(host, []byte("written"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = scanner.Remove(t.Context(), strayPath, seen[strayPath])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, strayPath) {
		t.Errorf("Remove(written file) = %v; want ErrChanged", err)
	}

	// Another file in place of the one the scan saw, which may get its inode.
	err = os.Remove(host)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, tree.root.Dir(), strayPath, "new")

	err = scanner.Remove(t.Context(), strayPath, seen[strayPath])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, strayPath) {
		t.Errorf("Remove(replaced file) = %v; want ErrChanged", err)
	}

	// A link to a directory in place of a lost one.
	err = os.RemoveAll(filepath.Join(tree.root.Dir(), "var", "cache", "old"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, tree.root.Dir(), "/var/cache/old", "/usr/share/foo")

	err = scanner.Remove(t.Context(), "/var/cache/old", seen["/var/cache/old"])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, "/usr/share/foo/a b.txt") {
		t.Errorf("Remove(link in place of a directory) = %v; want ErrChanged", err)
	}

	// Gone since the scan.
	err = os.Remove(filepath.Join(tree.root.Dir(), "etc", "fifo"))
	if err != nil {
		t.Fatal(err)
	}

	err = scanner.Remove(t.Context(), fifoPath, seen[fifoPath])
	if !errors.Is(err, lostfiles.ErrChanged) {
		t.Errorf("Remove(gone) = %v; want ErrChanged", err)
	}

	err = scanner.Remove(t.Context(), strayPath, nil)
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, strayPath) {
		t.Errorf("Remove(no file information) = %v; want ErrChanged", err)
	}
}

func TestRemoveRefusesDatabaseChanges(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	// A merge in progress, then a merged package.
	merging := filepath.Join(tree.root.Dir(), "var", "db", "pkg", "app-misc", "-MERGING-bar-1")
	vdbtest.Dir(t, tree.root.Dir(), "/var/db/pkg/app-misc/-MERGING-bar-1")

	err := scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrBusy) {
		t.Errorf("Remove() during a merge = %v; want ErrBusy", err)
	}

	err = os.Remove(merging)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Install(t, tree.root.Dir(), "app-misc/new-1", "0", "dir /opt")

	err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, leftover) {
		t.Errorf("Remove() after a merge = %v; want ErrChanged", err)
	}
}
