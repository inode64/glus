package update_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/update"
)

const (
	goSlot    = "dev-lang/go:0"
	oldGoSlot = "0/1.26.1"
	newGoSlot = "0/1.26.2"
	goBinding = ">=dev-lang/go-1.24:0/1.26.1="
	goSource  = ">=dev-lang/go-1.24:="
	goOld     = "dev-lang/go-1.26.1"
	goNew     = "dev-lang/go-1.26.2"
	buildDeps = "BDEPEND"
)

func rebuildTree(t *testing.T, recorded, source, installedSlot, newSlot string) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed(top+"-1", "0", map[string]string{buildDeps: recorded})
	tree.Installed(goOld, installedSlot, nil)
	tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, buildDeps: source})
	tree.Ebuild(portagetest.Main, goOld, map[string]string{keywordsVar: stable, slotVar: installedSlot})
	tree.Ebuild(portagetest.Main, goNew, map[string]string{keywordsVar: stable, slotVar: newSlot})

	return tree
}

func TestCompilerSubSlotRebuilds(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, recorded, source, installedSlot, newSlot string
		deep                                           bool
		want                                           update.Status
	}{
		{"compiler upgrade", goBinding, goSource, oldGoSlot, newGoSlot, true, update.StatusRebuild},
		{"outside targets", goBinding, goSource, oldGoSlot, newGoSlot, false, update.StatusCurrent},
		{"already replaced", goBinding, goSource, newGoSlot, newGoSlot, false, update.StatusRebuild},
		{"unchanged subslot", goBinding, goSource, oldGoSlot, oldGoSlot, true, update.StatusCurrent},
		{"no operator", goSlot, goSource, oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"star operator", "dev-lang/go:*", goSource, oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"fixed subslot", "dev-lang/go:0/1.26.1", goSource, oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"removed dependency", goBinding, "", oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"removed operator", goBinding, goSlot, oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"disabled recorded USE", "build? ( " + goBinding + " )", goSource, oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"disabled source flag", goBinding, "build? ( " + goSource + " )", oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"version constraint", goBinding, ">=dev-lang/go-2:=", oldGoSlot, newGoSlot, true, update.StatusCurrent},
		{"blocker", "!" + goBinding, goSource, oldGoSlot, newGoSlot, true, update.StatusCurrent},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tree := rebuildTree(t, test.recorded, test.source, test.installedSlot, test.newSlot)

			checker, results := check(t, tree, test.deep, top)
			if len(checker.Problems) > 0 {
				t.Fatal(checker.Problems)
			}

			result := results[0]
			if result.CP != top || result.Status != test.want {
				t.Fatalf("results %v; want %s %s", describeAll(results), test.want, top)
			}

			if test.want == update.StatusRebuild && !slices.Equal(result.RebuildReasons, []string{
				test.recorded + " -> " + map[bool]string{true: goNew, false: goOld}[test.deep] + ":0/1.26.2",
			}) {
				t.Errorf("rebuild reasons %v", result.RebuildReasons)
			}
		})
	}
}

func TestRebuildAlternativesAndMasks(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		prepare  func(*portagetest.Tree)
		name     string
		want     update.Status
		problems bool
	}{
		{name: "masked compiler", prepare: func(tree *portagetest.Tree) {
			tree.File("/etc/portage/package.mask/test", "="+goNew+"\n")
		}, want: update.StatusCurrent, problems: false},
		{name: "satisfied alternative", prepare: func(tree *portagetest.Tree) {
			tree.Installed(top+"-1", "0", map[string]string{buildDeps: "|| ( " + goBinding + " dev-lang/other )"})
			tree.Installed("dev-lang/other-1", "0", nil)
		}, want: update.StatusCurrent, problems: false},
		{name: "unsatisfied alternative", prepare: func(tree *portagetest.Tree) {
			tree.Installed(top+"-1", "0", map[string]string{buildDeps: "|| ( " + goBinding + " dev-lang/other )"})
		}, want: update.StatusRebuild, problems: false},
		{name: "upgraded consumer", prepare: func(tree *portagetest.Tree) {
			tree.Ebuild(portagetest.Main, top+"-2", map[string]string{keywordsVar: stable, buildDeps: goSource})
		}, want: update.StatusUpdate, problems: false},
		{name: "masked consumer", prepare: func(tree *portagetest.Tree) {
			tree.File("/etc/portage/package.mask/test", top+"\n")
		}, want: update.StatusUnavailable, problems: false},
		{name: "broken source dependency", prepare: func(tree *portagetest.Tree) {
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, buildDeps: "bad )"})
		}, want: update.StatusCurrent, problems: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tree := rebuildTree(t, goBinding, goSource, oldGoSlot, newGoSlot)
			test.prepare(tree)

			checker, results := check(t, tree, true, top)
			if results[0].Status != test.want || (len(checker.Problems) > 0) != test.problems {
				t.Errorf("results %v, problems %v", describeAll(results), checker.Problems)
			}
		})
	}
}

func TestRebuildEveryInstalledAndRuntimeDependencies(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"DEPEND", rdepend, "PDEPEND", buildDeps, "IDEPEND"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			tree := rebuildTree(t, goBinding, goSource, oldGoSlot, newGoSlot)
			tree.Installed(top+"-1", "0", map[string]string{key: goBinding + " " + goBinding})
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, key: goSource})

			_, results := check(t, tree, false)
			if results[0].Status != update.StatusRebuild || len(results[0].RebuildReasons) != 1 {
				t.Errorf("results %v; reasons %v", describeAll(results), results[0].RebuildReasons)
			}
		})
	}
}

func TestBrokenRebuildDependencyIsIncomplete(t *testing.T) {
	t.Parallel()

	tree := rebuildTree(t, "bad )", goSource, oldGoSlot, newGoSlot)

	checker, _ := check(t, tree, false, top)
	if len(checker.Problems) != 1 || !strings.Contains(checker.Problems[0], buildDeps) {
		t.Errorf("problems %v", checker.Problems)
	}
}
