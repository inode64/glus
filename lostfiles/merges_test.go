package lostfiles_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	// stoppedMerge is a merge of foo-2, whose version 1 is installed, that stopped.
	stoppedMerge = "/var/db/pkg/app-misc/-MERGING-foo-2"
	// absentMerge is a merge of a package that is not installed, which stopped too: an install that did not end.
	absentMerge = "/var/db/pkg/app-misc/-MERGING-bar-1"
)

// stopMerges leaves in the tree at dir the merges of foo-2 and bar-1, last changed two hours ago.
func stopMerges(t *testing.T, dir string) {
	t.Helper()

	vdbtest.File(t, dir, stoppedMerge+"/COUNTER", "12\n")
	vdbtest.File(t, dir, absentMerge+"/COUNTER", "13\n")

	old := time.Now().Add(-2 * time.Hour)

	for _, name := range []string{stoppedMerge, absentMerge} {
		err := os.Chtimes(filepath.Join(dir, name), old, old)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestScanReportsTheMergesThatStopped(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	stopMerges(t, tree.root.Dir())

	// The merges no longer stop the scan, and their directories are lost, though the rule of /var/db covers them.
	events, summary := scan(t, tree.config(t))

	want := append(slices.Clone(lostfilestest.Lost), "dir "+absentMerge+" [interrupted_merge]",
		"dir "+stoppedMerge+" [interrupted_merge]")

	if !slices.Equal(events.lost, want) || len(summary.Incomplete) != 0 {
		t.Fatalf("lost:\n%s\nwant:\n%s\nincomplete %q", strings.Join(events.lost, "\n"), strings.Join(want, "\n"),
			summary.Incomplete)
	}

	// So is a scan of the merge alone.
	events, _ = scan(t, tree.config(t), stoppedMerge)
	if !slices.Equal(events.lost, want[len(want)-1:]) {
		t.Errorf("scan of %s: lost %q", stoppedMerge, events.lost)
	}
}

func TestExplainTellsTheMergesThatStopped(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	stopMerges(t, tree.root.Dir())

	scanner, err := lostfiles.New(t.Context(), tree.config(t))
	if err != nil {
		t.Fatal(err)
	}

	explanation, err := scanner.Explain(t.Context(), stoppedMerge)
	if err != nil || !explanation.Lost() || explanation.Merge == nil ||
		explanation.Merge.CPV.String() != "app-misc/foo-2" || !slices.Equal(explanation.Merge.Installed, []string{"1"}) {
		t.Errorf("Explain(%s) = %+v, %v; want lost as the merge of foo-2", stoppedMerge, explanation, err)
	}

	explanation, err = scanner.Explain(t.Context(), absentMerge)
	if err != nil || !explanation.Lost() || explanation.Merge == nil || len(explanation.Merge.Installed) != 0 {
		t.Errorf("Explain(%s) = %+v, %v; want lost as the merge of bar-1, not installed", absentMerge, explanation, err)
	}

	// A merge in progress is not.
	vdbtest.Dir(t, tree.root.Dir(), "/var/db/pkg/app-misc/-MERGING-baz-1")

	explanation, err = scanner.Explain(t.Context(), "/var/db/pkg/app-misc/-MERGING-baz-1")
	if err != nil || explanation.Lost() || explanation.Merge != nil {
		t.Errorf("Explain(-MERGING-baz-1) = %+v, %v; want it covered by the rule", explanation, err)
	}
}

func TestRemoveDeletesTheMergesThatStopped(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	stopMerges(t, tree.root.Dir())
	scanner, seen := lostInfo(t, tree.config(t))

	// The removal changes the database: the next removal still goes, as the change was the scanner's own.
	for _, name := range []string{stoppedMerge, absentMerge, strayPath} {
		_, err := scanner.Remove(t.Context(), name, seen[name])
		if err != nil || exists(t, tree.root, name) {
			t.Errorf("Remove(%s) = %v; want it gone", name, err)
		}
	}

	if !exists(t, tree.root, "/var/db/pkg/app-misc/foo-1/CONTENTS") {
		t.Error("the record of foo-1 was removed")
	}
}
