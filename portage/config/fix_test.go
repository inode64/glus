package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	globalUse = "/etc/portage/package.use/10_global.conf"
	localUse  = "/etc/portage/package.use/99_local.conf"
	fooIUSE   = "ssl doc +zlib static"
)

// TestFixTakesAwayWhatChangesNothing holds Fix to its simplification of package.use: a flag that no version
// declares goes, and one whose USE the rest of the configuration gives; of two files that set a flag alike, the
// later loses it, and the earlier keeps it.
func TestFixTakesAwayWhatChangesNothing(t *testing.T) {
	t.Parallel()

	tree := fixTree(t)
	fixes := fix(t, tree, false)

	assertFixed(t, fixes, localUse, "")
	assertFixed(t, fixes, globalUse, "# Shared.\napp-misc/foo doc\n")

	// The fixes come in the order that Portage reads the files, though the later is judged first.
	assertFindings(t, slices.Concat(fixes[0].Findings, fixes[1].Findings), "redundant app-misc/foo ssl",
		"unused app-misc/foo gone", "redundant app-misc/foo doc", "redundant app-misc/foo zlib")
}

// TestFixKeepsRedundantFlags holds Fix to the flags that change nothing when asked to keep them: only those that no
// version declares go.
func TestFixKeepsRedundantFlags(t *testing.T) {
	t.Parallel()

	fixes := fix(t, fixTree(t), true)

	assertFixed(t, fixes, localUse, "app-misc/foo doc zlib\n")
	assertFixed(t, fixes, globalUse, "# Shared.\napp-misc/foo doc ssl\n")
}

// TestFixKeepsTheOrderThatDecides holds Fix to the order of two rules with wildcards that match the same package:
// as Portage applies the first written last, ordering them by atom would change the USE, and Fix keeps their order.
func TestFixKeepsTheOrderThatDecides(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{iuseVar: fooIUSE, keywordsVar: stableKeywords})
	tree.File(localUse, "dev-lang/go doc\napp-misc/* doc\n*/foo -doc\n")
	tree.Ebuild(portagetest.Main, "dev-lang/go-1", map[string]string{iuseVar: "doc", keywordsVar: stableKeywords})

	assertFixed(t, fix(t, tree, false), localUse, "app-misc/* doc\n*/foo -doc\ndev-lang/go doc\n")
}

// TestFixSkips holds Fix to the files it is told to leave: with a reason it tells it, without one it says nothing.
func TestFixSkips(t *testing.T) {
	t.Parallel()

	tree := fixTree(t)

	cfg := load(t, tree)

	fixes, err := cfg.Fix(t.Context(), config.FixOptions{
		Skip: func(file string) (string, bool) {
			if file == localUse {
				return "it is a link", true
			}

			return "", file == globalUse
		},
		Installed: nil, Ebuilds: nil, KeepRedundant: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(fixes) != 1 || fixes[0].File != localUse || fixes[0].Kept != "it is a link" {
		t.Errorf("fixes %+v, want %s kept as a link", fixes, localUse)
	}
}

// TestFixTakesAwayAChain holds Fix to the flags that change nothing only once another went: a local flag that
// undoes a shared one, which the profile already gives. One Fix takes both away, and a second finds nothing.
func TestFixTakesAwayAChain(t *testing.T) {
	t.Parallel()

	tree := fixTree(t)
	tree.File(globalUse, "app-misc/foo -ssl\n")
	tree.File(localUse, "app-misc/foo ssl\n")

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, globalUse, "")
	assertFixed(t, fixes, localUse, "")
	assertFindings(t, slices.Concat(fixes[0].Findings, fixes[1].Findings), "redundant app-misc/foo -ssl",
		"redundant app-misc/foo ssl")

	for _, item := range fixes {
		tree.File(item.File, item.After)
	}

	for _, item := range fix(t, tree, false) {
		if item.After != item.Before {
			t.Errorf("a second fix changes %s from %q to %q", item.File, item.Before, item.After)
		}
	}
}

// TestFixKeepsTheEbuildsItRead holds Fix to the ebuilds that it keeps for the next Fix: those it read, though
// they changed since.
func TestFixKeepsTheEbuildsItRead(t *testing.T) {
	t.Parallel()

	tree := fixTree(t)
	ebuilds := config.NewEbuilds()
	first := fixWith(t, tree, ebuilds, false)

	err := os.RemoveAll(filepath.Join(tree.Dir, portagetest.MainLocation, "app-misc"))
	if err != nil {
		t.Fatal(err)
	}

	again := fixWith(t, tree, ebuilds, false)
	if !slices.EqualFunc(first, again, func(one, other config.FileFix) bool {
		return one.After == other.After && slices.Equal(one.Notes, other.Notes)
	}) {
		t.Fatalf("again %+v, first %+v", again, first)
	}

	if afresh := fix(t, tree, false); slices.EqualFunc(first, afresh, func(one, other config.FileFix) bool {
		return one.After == other.After && slices.Equal(one.Notes, other.Notes)
	}) {
		t.Fatalf("without the ebuilds, %+v", afresh)
	}
}

// fixTree is a tree whose profile sets ssl, with app-misc/foo-1 of IUSE fooIUSE, and two files of package.use that
// repeat each other.
func fixTree(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(baseProfile+"/make.defaults", "USE=\"ssl\"\n")
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{iuseVar: fooIUSE, keywordsVar: stableKeywords})
	tree.File(globalUse, "# Shared.\napp-misc/foo ssl doc\n")
	tree.File(localUse, "app-misc/foo doc zlib gone\n")

	return tree
}

func fix(t *testing.T, tree *portagetest.Tree, keepRedundant bool) []config.FileFix {
	t.Helper()

	return fixWith(t, tree, nil, keepRedundant)
}

func fixWith(t *testing.T, tree *portagetest.Tree, ebuilds *config.Ebuilds, keepRedundant bool) []config.FileFix {
	t.Helper()

	fixes, err := load(t, tree).Fix(t.Context(), config.FixOptions{
		Skip:      func(string) (string, bool) { return "", false },
		Installed: nil, Ebuilds: ebuilds, KeepRedundant: keepRedundant,
	})
	if err != nil {
		t.Fatal(err)
	}

	return fixes
}

func assertFixed(t *testing.T, fixes []config.FileFix, file, want string) {
	t.Helper()

	index := slices.IndexFunc(fixes, func(item config.FileFix) bool { return item.File == file })
	if index < 0 {
		t.Fatalf("%s: not fixed", file)
	}

	if got := fixes[index]; got.After != want || got.Kept != "" {
		t.Errorf("%s:\n%s\nkept %q\nwant:\n%s", file, got.After, got.Kept, want)
	}

	if strings.Contains(fixes[index].After, "\n\n\n") {
		t.Errorf("%s: blank lines left", file)
	}
}

func assertFindings(t *testing.T, findings []config.Finding, want ...string) {
	t.Helper()

	got := make([]string, 0, len(findings))
	for _, item := range findings {
		got = append(got, item.Kind+" "+item.Entry)
	}

	if !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
}
