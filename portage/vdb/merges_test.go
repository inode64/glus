package vdb_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	stoppedMerge = "/var/db/pkg/app-misc/-MERGING-foo-2"
	runningMerge = "/var/db/pkg/app-misc/-MERGING-bar-1"
)

// merging is a tree where a merge of foo-2, whose version 1 is installed, stopped two hours ago, and one of bar-1
// began now.
func merging(t *testing.T) (string, *vdb.DB) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.Install(t, dir, "app-misc/foo-1", "0", "obj /usr/bin/foo 0 1")
	vdbtest.File(t, dir, stoppedMerge+"/COUNTER", "12\n")
	vdbtest.Dir(t, dir, runningMerge)

	old := time.Now().Add(-2 * time.Hour)

	err := os.Chtimes(filepath.Join(dir, stoppedMerge), old, old)
	if err != nil {
		t.Fatal(err)
	}

	root, err := fsroot.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	database, err := vdb.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	return dir, database
}

// stopped are the directories of the interrupted merges, and busy what Busy lists.
func stopped(t *testing.T, database *vdb.DB) ([]string, []string) {
	t.Helper()

	merges, err := database.Merges(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var dirs []string

	for _, merge := range merges {
		if merge.Interrupted {
			dirs = append(dirs, merge.Dir)
		}
	}

	busy, err := database.Busy(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return dirs, busy
}

func TestMergesTellTheOnesThatStopped(t *testing.T) {
	t.Parallel()

	_, database := merging(t)

	merges, err := database.Merges(t.Context())
	if err != nil || len(merges) != 2 {
		t.Fatalf("Merges() = %+v, %v; want bar-1 and foo-2", merges, err)
	}

	running, interrupted := merges[0], merges[1]
	if running.Dir != runningMerge || running.CPV.String() != "app-misc/bar-1" || running.Interrupted ||
		len(running.Installed) != 0 {
		t.Errorf("merge of bar-1 = %+v; want one in progress, of a package not installed", running)
	}

	if interrupted.Dir != stoppedMerge || !interrupted.Interrupted ||
		!slices.Equal(interrupted.Installed, []string{"1"}) || time.Since(interrupted.Changed) < time.Hour {
		t.Errorf("merge of foo-2 = %+v; want an interrupted one, with foo-1 installed", interrupted)
	}
}

func TestMergesStopOnlyWhenNothingMerges(t *testing.T) {
	t.Parallel()

	dir, database := merging(t)

	// A tree that runs nothing has no processes: what matters is how long the directory has been left.
	dirs, busy := stopped(t, database)
	if !slices.Equal(dirs, []string{stoppedMerge}) || !slices.Equal(busy, []string{"app-misc/-MERGING-bar-1"}) {
		t.Errorf("interrupted %q, busy %q; want foo-2 interrupted and bar-1 busy", dirs, busy)
	}

	// While emerge runs, no merge stopped.
	vdbtest.File(t, dir, "/proc/1/comm", "init\n")
	vdbtest.File(t, dir, "/proc/42/comm", "emerge\n")

	dirs, busy = stopped(t, database)
	if len(dirs) != 0 || len(busy) != 2 {
		t.Errorf("with emerge running, interrupted %q, busy %q; want none interrupted and both busy", dirs, busy)
	}

	// Once it ends, the system shows that nothing merges.
	vdbtest.File(t, dir, "/proc/42/comm", "bash\n")

	dirs, _ = stopped(t, database)
	if !slices.Equal(dirs, []string{stoppedMerge}) {
		t.Errorf("after emerge, interrupted %q; want foo-2", dirs)
	}

	// Without init, the processes of root may be hidden: nothing tells that emerge is not running.
	err := os.RemoveAll(filepath.Join(dir, "proc", "1"))
	if err != nil {
		t.Fatal(err)
	}

	dirs, _ = stopped(t, database)
	if len(dirs) != 0 {
		t.Errorf("with the processes of root hidden, interrupted %q; want none", dirs)
	}
}

func TestMergeAtFindsTheMergeOfADirectory(t *testing.T) {
	t.Parallel()

	_, database := merging(t)

	merge, found, err := database.MergeAt(t.Context(), stoppedMerge)
	if err != nil || !found || merge.CPV.String() != "app-misc/foo-2" {
		t.Errorf("MergeAt(%s) = %+v, %v, %v; want the merge of foo-2", stoppedMerge, merge, found, err)
	}

	others := []string{"/var/db/pkg/app-misc/foo-1", "/var/db/pkg/app-misc/-MERGING-gone-1", "/tmp/-MERGING-foo-2"}
	for _, name := range others {
		_, found, err = database.MergeAt(t.Context(), name)
		if err != nil || found {
			t.Errorf("MergeAt(%s) = %v, %v; want no merge", name, found, err)
		}
	}
}
