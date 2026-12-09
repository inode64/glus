package world_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/portagelock"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
	"github.com/inode64/glus/portage/world"
)

const (
	kept     = "app-misc/kept"
	keywords = "KEYWORDS"
	selected = "# selected packages\napp-misc/kept\napp-misc/gone\napp-misc/masked\n" +
		"app-misc/uninstalled\nnot-an-atom\n"
)

func fixture(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed(kept+"-1", "0", nil)
	tree.Installed("app-misc/gone-1", "0", nil)
	tree.Installed("app-misc/masked-1", "0", nil)
	tree.Ebuild(portagetest.Main, kept+"-1", map[string]string{keywords: "amd64"})
	tree.Ebuild(portagetest.Main, "app-misc/masked-1", map[string]string{keywords: "~amd64"})
	tree.File(config.WorldFile, selected)
	tree.File(config.WorldSetsFile, "@custom\n")
	tree.File("/etc/portage/sets/custom", kept+"\n")

	return tree
}

func TestCheckIsReadOnly(t *testing.T) {
	t.Parallel()
	tree := fixture(t)

	report, err := world.Review(t.Context(), tree.Root(), false)
	if err != nil || len(report.Problems) != 0 || len(report.Findings) != 4 {
		t.Fatalf("check: %+v, %v", report, err)
	}

	for _, finding := range report.Findings {
		if finding.Removed {
			t.Errorf("check removed: %+v", finding)
		}
	}

	assertFile(t, tree, selected)
	assertNoLock(t, tree)
}

func TestRepairPreservesInstalledSelectionsAndPermissions(t *testing.T) {
	t.Parallel()
	tree := fixture(t)
	file := filepath.Join(tree.Dir, config.WorldFile)

	err := os.Chmod(file, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	report, err := world.Review(t.Context(), tree.Root(), true)
	if err != nil || len(report.Problems) != 0 || len(report.Findings) != 4 {
		t.Fatalf("repair: %+v, %v", report, err)
	}

	for _, finding := range report.Findings {
		if finding.Removed != finding.Removable {
			t.Errorf("unexpected repair: %+v", finding)
		}
	}

	want := strings.ReplaceAll(strings.ReplaceAll(selected, "app-misc/uninstalled\n", ""), "not-an-atom\n", "")
	assertFile(t, tree, want)

	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode not preserved: %v, %v", info, err)
	}
}

func TestSelectionsMatchVersionSlotAndRepository(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Installed(kept+"-1-r1", "0/1", nil)
	tree.Ebuild(portagetest.Main, kept+"-1-r1", map[string]string{"SLOT": "0/1", keywords: "amd64"})
	want := "=" + kept + "-1-r1:0/1::gentoo\n"
	tree.File(config.WorldFile, want+">="+kept+"-2\n"+kept+":1\n"+kept+"::other\n")

	report, err := world.Review(t.Context(), tree.Root(), true)
	if err != nil || len(report.Problems) != 0 || len(report.Findings) != 3 {
		t.Fatalf("selection constraints: %+v, %v", report, err)
	}

	assertFile(t, tree, want)
}

func assertNoLock(t *testing.T, tree *portagetest.Tree) {
	t.Helper()

	_, err := tree.Root().Lstat("/var/lib/portage/.world.portage_lockfile")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a check created a lock: %v", err)
	}
}

func assertFile(t *testing.T, tree *portagetest.Tree, want string) {
	t.Helper()

	got, err := tree.Root().ReadFile(config.WorldFile)
	if err != nil || string(got) != want {
		t.Fatalf("world = %q, %v; want %q", got, err, want)
	}
}

func TestIncompleteChecksDoNotRepairAnything(t *testing.T) {
	t.Parallel()

	for _, problem := range []string{"unknown set", "missing slot", "busy"} {
		t.Run(problem, func(t *testing.T) {
			t.Parallel()

			tree := fixture(t)

			switch problem {
			case "unknown set":
				tree.File(config.WorldSetsFile, "@dynamic\n")
			case "missing slot":
				tree.File("/var/db/pkg/"+kept+"-1/SLOT", "")
				tree.File(config.WorldSetsFile, kept+":1\n")
			case "busy":
				vdbtest.Dir(t, tree.Dir, "/var/db/pkg/app-misc/incomplete-1")
			}

			report, err := world.Review(t.Context(), tree.Root(), true)
			if err == nil && len(report.Problems) == 0 {
				t.Fatalf("incomplete check succeeded: %+v", report)
			}

			assertFile(t, tree, selected)
		})
	}
}

// An installed selection whose ebuild has no current cache entry is retained whatever its visibility, so the other
// entries are still repaired.
func TestMissingMetadataLeavesVisibilityUnknown(t *testing.T) {
	t.Parallel()

	for _, cache := range []string{"stale", "missing"} {
		t.Run(cache, func(t *testing.T) {
			t.Parallel()

			tree := fixture(t)
			if cache == "stale" {
				tree.Ebuild(portagetest.Main, kept+"-1", map[string]string{"_md5_": portagetest.StaleDigest})
			} else {
				tree.File(portagetest.MainLocation+"/metadata/md5-cache/"+kept+"-1", "")
			}

			report, err := world.Review(t.Context(), tree.Root(), true)
			if err != nil || len(report.Problems) != 0 || len(report.Findings) != 5 {
				t.Fatalf("review: %+v, %v", report, err)
			}

			unknown := report.Findings[0]
			if unknown.Entry != kept || unknown.Removable ||
				!strings.HasPrefix(unknown.Reason, "visibility unknown: ") {
				t.Errorf("finding of %s: %+v", kept, unknown)
			}

			want := strings.ReplaceAll(strings.ReplaceAll(selected, "app-misc/uninstalled\n", ""), "not-an-atom\n", "")
			assertFile(t, tree, want)
		})
	}
}

func TestRepairRespectsLocksCancellationAndSymlinks(t *testing.T) {
	t.Parallel()

	tree := fixture(t)
	lock, err := portagelock.Lock(filepath.Join(tree.Dir, config.WorldFile))
	if err != nil {
		t.Fatal(err)
	}

	_, err = world.Review(t.Context(), tree.Root(), true)
	if !errors.Is(err, portagelock.ErrBusy) {
		t.Errorf("locked: %v", err)
	}

	closeErr := lock.Close()
	if closeErr != nil {
		t.Fatal(closeErr)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = world.Review(ctx, tree.Root(), true)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}

	assertFile(t, tree, selected)

	err = os.Rename(filepath.Join(tree.Dir, config.WorldFile), filepath.Join(tree.Dir, "selected"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, tree.Dir, config.WorldFile, "/selected")

	_, err = world.Review(t.Context(), tree.Root(), true)
	if err == nil {
		t.Fatal("replaced a symbolic link")
	}

	assertFile(t, tree, selected)
}
