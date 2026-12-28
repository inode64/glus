package world_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	stable   = "amd64"
	selected = "# selected packages\napp-misc/kept\napp-misc/gone\napp-misc/masked\n" +
		"app-misc/uninstalled\nnot-an-atom\n"
)

func fixture(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed(kept+"-1", "0", nil)
	tree.Installed("app-misc/gone-1", "0", nil)
	tree.Installed("app-misc/masked-1", "0", nil)
	tree.Ebuild(portagetest.Main, kept+"-1", map[string]string{keywords: stable})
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
	tree.Ebuild(portagetest.Main, kept+"-1-r1", map[string]string{slotVar: "0/1", keywords: stable})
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

// TestRepairKeepsAnEntryWithANote has lines of world with words after the atom. Portage takes the first word of each
// line for the entry and leaves the rest aside, so the packages are selected: their lines are valid, and a repair
// that takes them away lets emerge --depclean remove the packages. The sets read their lines alike.
func TestRepairKeepsAnEntryWithANote(t *testing.T) {
	t.Parallel()

	const selection = kept + " needed by hand\n" + kept + ":0\t; note\n"

	tree := portagetest.New(t)
	tree.Installed(kept+"-1", "0", nil)
	tree.Ebuild(portagetest.Main, kept+"-1", map[string]string{keywords: stable})
	tree.File(config.WorldFile, selection)
	tree.File(config.WorldSetsFile, "@custom of ours\n")
	tree.File("/etc/portage/sets/custom", kept+" and why\n")

	report, err := world.Review(t.Context(), tree.Root(), true)
	if err != nil || len(report.Problems) != 0 || len(report.Findings) != 0 {
		t.Errorf("repair: %+v, %v; want no findings", report, err)
	}

	assertFile(t, tree, selection)

	cfg, err := config.Load(tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	for _, set := range []string{config.SetSelected, "custom"} {
		deps, setErr := cfg.Set(set)
		if setErr != nil || len(deps) == 0 || deps[0].Text != kept {
			t.Errorf("@%s = %v, %v; want %s", set, deps, setErr, kept)
		}
	}
}

// TestAnEntryInTheFileOfTheOthersIsNotSelected has a set in world and a package in world_sets, as someone who edits
// the files by hand may write them. Portage passes over both, so emerge --depclean removes what they name, and a
// review that calls them clean hides it. They stay in the files: whoever wrote them wanted them selected.
func TestAnEntryInTheFileOfTheOthersIsNotSelected(t *testing.T) {
	t.Parallel()

	const (
		packages = kept + "\n@custom\n"
		sets     = "app-misc/other\n@empty\n"
	)

	tree := portagetest.New(t)

	for _, cp := range []string{kept, "app-misc/other", "app-misc/custom"} {
		tree.Installed(cp+"-1", "0", nil)
		tree.Ebuild(portagetest.Main, cp+"-1", map[string]string{keywords: stable})
	}

	tree.File(config.WorldFile, packages)
	tree.File(config.WorldSetsFile, sets)
	tree.File("/etc/portage/sets/custom", "app-misc/custom\n")
	tree.File("/etc/portage/sets/empty", "")

	report, err := world.Review(t.Context(), tree.Root(), true)
	if err != nil || len(report.Problems) != 0 {
		t.Fatalf("repair: %+v, %v", report, err)
	}

	told := make([]string, 0, len(report.Findings))

	for _, finding := range report.Findings {
		told = append(told, finding.Entry)

		if finding.Removable || finding.Removed || !strings.Contains(finding.Reason, "not selected") {
			t.Errorf("finding %+v; want an entry that is not selected, retained", finding)
		}
	}

	if want := []string{"@custom", "app-misc/other"}; !slices.Equal(told, want) {
		t.Errorf("entries told: %q; want %q", told, want)
	}

	assertFile(t, tree, packages)

	cfg, err := config.Load(tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	deps, err := cfg.Set(config.SetSelected)
	if err != nil || len(deps) != 1 || deps[0].Text != kept {
		t.Errorf("@selected = %v, %v; want %s alone", deps, err, kept)
	}
}
