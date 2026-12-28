package lostfiles_test

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	leftover = "/usr/share/foo/leftover"
	bashPath = "/usr/bin/bash"
	// damagedCPV is a package whose CONTENTS has a damaged line.
	damagedCPV = "app-misc/damaged-1"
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
		_, err := scanner.Remove(t.Context(), name, seen[name])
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

		_, err := scanner.Remove(t.Context(), name, info)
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

// A line of CONTENTS that cannot be read, as one that a crash cut, records a file that then reads as lost.
func TestDamagedRecordsMakeTheScanIncompleteAndRefuseRemovals(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	owned := bashPath + "-owned"

	vdbtest.File(t, dir, owned, "x")
	vdbtest.Install(t, dir, damagedCPV, "0", "dir /usr/bin", "obj "+owned+" 9dd4e4611")
	stopMerges(t, dir)

	events, summary := scan(t, tree.config(t))
	if !slices.Contains(events.lost, "file "+owned) || !slices.Equal(summary.Incomplete,
		[]string{"damaged CONTENTS lines of " + damagedCPV + ": what they record reads as lost"}) {
		t.Errorf("lost %q, incomplete %q; want "+damagedCPV+" named", events.lost, summary.Incomplete)
	}

	scanner, seen := lostInfo(t, tree.config(t))

	for _, name := range []string{owned, leftover} {
		_, err := scanner.Remove(t.Context(), name, seen[name])
		if !errors.Is(err, lostfiles.ErrUnchecked) || !strings.Contains(err.Error(), damagedCPV) ||
			!exists(t, tree.root, name) {
			t.Errorf("Remove(%s) = %v; want ErrUnchecked with "+damagedCPV+", and the path kept", name, err)
		}
	}

	// No package records the directory of an interrupted merge, whatever the damaged lines hold.
	_, err := scanner.Remove(t.Context(), absentMerge, seen[absentMerge])
	if err != nil || exists(t, tree.root, absentMerge) {
		t.Errorf("Remove(%s) = %v; want it gone", absentMerge, err)
	}
}

// A "dir" rule below a lost directory, as "dir /usr/**/__pycache__" in the site-packages of a removed Python, does
// not keep it, and neither does a "generated" one, as the fonts.dir of a font directory that no package records; a
// plain rule that covers a file in that directory still does, even after a "generated" one for the same file.
func TestRemoveIgnoresDirAndGeneratedRulesBelow(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		rules string
		want  string
	}{
		{rules: "dir /usr/**/sub\n", want: ""},
		{rules: "dir /usr/**/sub\n/usr/**/sub/two\n", want: leftover + "/sub/two below it is expected by rule extra.conf:2"},
		{rules: "generated /usr/**/sub/two\ngenerated /usr/share/foo/leftover/one\n", want: ""},
		{
			rules: "generated /usr/**/two\n" + leftover + "/sub/two\n",
			want:  leftover + "/sub/two below it is expected by rule extra.conf:2",
		},
	} {
		tree := newFixture(t)
		cfg := tree.config(t)

		extra, err := rules.Parse("extra.conf", strings.NewReader(test.rules))
		if err != nil {
			t.Fatal(err)
		}

		cfg.Rules = append(cfg.Rules, extra)
		scanner, seen := lostInfo(t, cfg)

		if seen[leftover] == nil {
			t.Fatalf("rules %q: the scan did not report %s", test.rules, leftover)
		}

		_, err = scanner.Remove(t.Context(), leftover, seen[leftover])

		switch {
		case test.want == "" && (err != nil || exists(t, tree.root, leftover)):
			t.Errorf("rules %q: Remove(%s) = %v; want it gone", test.rules, leftover, err)
		case test.want != "" && (!errors.Is(err, lostfiles.ErrNotLost) || !strings.Contains(err.Error(), test.want)):
			t.Errorf("rules %q: Remove(%s) = %v; want ErrNotLost with %q", test.rules, leftover, err, test.want)
		case test.want != "" && !exists(t, tree.root, leftover+"/sub/two"):
			t.Errorf("rules %q: the refused directory lost a file", test.rules)
		}
	}
}

func TestRemoveRefusesMountsBelow(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	cfg := tree.config(t)

	// The tree on one file system, and another one mounted below the lost directory.
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:22 / " + tree.root.Dir() + " rw - ext4 /dev/sdc1 rw\n" +
		"40 23 0:50 / " + tree.root.Dir() + leftover + "/sub rw - ext4 /dev/sdd1 rw\n"

	cfg.MountInfo = lostfilestest.MountInfo(t, table)
	scanner, seen := lostInfo(t, cfg)

	_, err := scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrInUse) || !strings.HasSuffix(err.Error(), "/sub below it is a mount point (ext4)") {
		t.Errorf("Remove() = %v; want the mount refused", err)
	}

	if !exists(t, tree.root, leftover+"/sub/two") {
		t.Error("the files below the mount were removed")
	}

	// A scan that enters mounts reports the mount point below a lost directory as lost too; it stays.
	cfg.CrossMounts, cfg.Expand = true, true
	scanner, seen = lostInfo(t, cfg)
	sub := leftover + "/sub"

	_, err = scanner.Remove(t.Context(), sub, seen[sub])
	if !errors.Is(err, lostfiles.ErrInUse) || !strings.HasSuffix(err.Error(), ": in use: it is a mount point (ext4)") ||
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

	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"40 22 0:50 / " + tree.root.Dir() + leftover + "/sub rw - ext4 /dev/sdd1 rw\n"

	mountinfo := lostfilestest.MountInfo(t, table)

	cfg := tree.config(t)
	cfg.MountInfo = mountinfo

	cfg.Root = vdbtest.Root(t, link)

	scanner, seen := lostInfo(t, cfg)

	_, err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrInUse) || !exists(t, tree.root, leftover+"/sub/two") {
		t.Errorf("Remove() = %v; want the mount below it refused", err)
	}
}

// namespaceTest names the test that runs again in a namespace of its own.
const namespaceTest = "GLUS_TEST_NAMESPACE"

// inNamespace runs the test again as root of new user and mount namespaces, where it can mount file systems, and
// tells whether this is that run. It skips the test where such namespaces are not allowed, or the run in them
// skipped it.
func inNamespace(t *testing.T) bool {
	t.Helper()

	if os.Getenv(namespaceTest) == t.Name() {
		return true
	}

	args := []string{"-test.run=^" + t.Name() + "$", "-test.v"}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...) //nolint:gosec // The test binary runs this test.
	cmd.Env = append(os.Environ(), namespaceTest+"="+t.Name())
	cmd.SysProcAttr = new(syscall.SysProcAttr)
	cmd.SysProcAttr.Cloneflags = syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS
	cmd.SysProcAttr.UidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}
	cmd.SysProcAttr.GidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}

	out, err := cmd.CombinedOutput()

	var exited *exec.ExitError

	switch {
	case errors.As(err, &exited):
		t.Fatalf("in a namespace: %v\n%s", err, out)
	case err != nil:
		t.Skipf("no user and mount namespaces: %v", err)
	case strings.Contains(string(out), "--- SKIP: "+t.Name()):
		t.Skipf("in a namespace: %s", out)
	}

	return false
}

func TestRemoveRefusesADirectoryOnAnotherDevice(t *testing.T) {
	t.Parallel()

	if !inNamespace(t) {
		return
	}

	// Without a mount table, as in a chroot without /proc, the device tells the mount point.
	tree := newFixture(t)
	cfg := tree.config(t)
	cfg.MountInfo = filepath.Join(t.TempDir(), "missing")

	err := syscall.Mount("tmpfs", tree.root.Host(leftover), "tmpfs", 0, "")
	// Ubuntu lets an unprivileged user create the namespaces, and then AppArmor refuses the mount.
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		t.Skipf("no mounts in the namespace: %v", err)
	}

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		unmountErr := syscall.Unmount(tree.root.Host(leftover), 0)
		if unmountErr != nil {
			t.Error(unmountErr)
		}
	})
	vdbtest.File(t, tree.root.Dir(), leftover+"/two", "2\n")

	scanner, seen := lostInfo(t, cfg)
	if _, reported := seen[leftover]; reported {
		t.Errorf("%s, on another device, reported lost", leftover)
	}

	info, err := tree.root.Lstat(leftover)
	if err != nil {
		t.Fatal(err)
	}

	_, err = scanner.Remove(t.Context(), leftover, info)
	if !errors.Is(err, lostfiles.ErrNotLost) || !exists(t, tree.root, leftover+"/two") {
		t.Errorf("Remove() = %v; want the other device refused", err)
	}
}

func TestRemoveTakesThePathsOfTheScan(t *testing.T) {
	t.Parallel()

	// /var/lib/docker, a local file system of its own, scanned alone: a scan enters a path it is given.
	tree := newFixture(t)
	junk := "/var/lib/docker/junk"
	vdbtest.File(t, tree.root.Dir(), junk, "j\n")

	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"41 22 0:51 / " + tree.root.Dir() + "/var/lib/docker rw - ext4 /dev/sde1 rw\n"

	mountinfo := lostfilestest.MountInfo(t, table)

	cfg := tree.config(t)
	cfg.MountInfo = mountinfo

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	seen := map[string]fs.FileInfo{}

	_, err = scanner.Scan(t.Context(), []string{"/var/lib/docker"}, func(event lostfiles.Event) error {
		seen[event.Path] = event.Info

		return nil
	})
	if err != nil || seen[junk] == nil {
		t.Fatalf("Scan() = %v, saw %v; want %s", err, seen, junk)
	}

	_, err = scanner.Remove(t.Context(), junk, seen[junk])
	if err != nil || exists(t, tree.root, junk) {
		t.Errorf("Remove(%s) = %v; want it gone, as the scan reported it", junk, err)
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

	_, err = scanner.Remove(t.Context(), strayPath, seen[strayPath])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, strayPath) {
		t.Errorf("Remove(written file) = %v; want ErrChanged", err)
	}

	// Another file in place of the one the scan saw, which may get its inode.
	err = os.Remove(host)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, tree.root.Dir(), strayPath, "new")

	_, err = scanner.Remove(t.Context(), strayPath, seen[strayPath])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, strayPath) {
		t.Errorf("Remove(replaced file) = %v; want ErrChanged", err)
	}

	// A link to a directory in place of a lost one: to another lost one, as a link to a recorded path is not lost.
	err = os.RemoveAll(filepath.Join(tree.root.Dir(), "var", "cache", "old"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, tree.root.Dir(), "/var/cache/old", leftover)

	_, err = scanner.Remove(t.Context(), "/var/cache/old", seen["/var/cache/old"])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, leftover+"/sub/two") {
		t.Errorf("Remove(link in place of a directory) = %v; want ErrChanged", err)
	}

	// Gone since the scan.
	err = os.Remove(filepath.Join(tree.root.Dir(), "etc", "fifo"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = scanner.Remove(t.Context(), fifoPath, seen[fifoPath])
	if !errors.Is(err, lostfiles.ErrChanged) {
		t.Errorf("Remove(gone) = %v; want ErrChanged", err)
	}

	_, err = scanner.Remove(t.Context(), strayPath, nil)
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

	_, err := scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrBusy) {
		t.Errorf("Remove() during a merge = %v; want ErrBusy", err)
	}

	err = os.Remove(merging)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Install(t, tree.root.Dir(), "app-misc/new-1", "0", "dir /opt")

	_, err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrChanged) || !exists(t, tree.root, leftover) {
		t.Errorf("Remove() after a merge = %v; want ErrChanged", err)
	}
}

// Trigger: a lost directory holds a directory whose name is not UTF-8, as "caf\xe9" from an old backup. io/fs takes
// such a name for invalid, so the check of what is below failed and the directory could never be deleted.
func TestRemoveDeletesADirectoryWithNamesThatAreNotUTF8(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	vdbtest.File(t, tree.root.Dir(), leftover+"/caf\xe9/menu", "x")

	scanner, seen := lostInfo(t, tree.config(t))

	_, err := scanner.Remove(t.Context(), leftover, seen[leftover])
	if err != nil || exists(t, tree.root, leftover) {
		t.Errorf("Remove(%s) = %v; want it gone", leftover, err)
	}
}
