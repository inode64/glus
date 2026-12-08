package update_test

import (
	"slices"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/update"
)

func reverseTree(t *testing.T, upgraded bool) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	if upgraded {
		tree.Installed(goNew, newGoSlot, nil)
	} else {
		tree.Installed(goOld, oldGoSlot, nil)
	}

	tree.Installed(top+"-1", "0", map[string]string{buildDeps: goBinding})
	tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, buildDeps: goSource})
	tree.Ebuild(portagetest.Main, goOld, map[string]string{keywordsVar: stable, slotVar: oldGoSlot})
	tree.Ebuild(portagetest.Main, goNew, map[string]string{keywordsVar: stable, slotVar: newGoSlot})

	return tree
}

func TestCompilerQueryIncludesConsumersBeforeAndAfterUpgrade(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		upgraded bool
		deep     bool
		want     update.Status
	}{
		{false, false, update.StatusUpdate},
		{false, true, update.StatusUpdate},
		{true, false, update.StatusCurrent},
		{true, true, update.StatusCurrent},
	} {
		tree := reverseTree(t, test.upgraded)

		checker, results := check(t, tree, test.deep, "go")
		if len(checker.Problems) != 0 || len(results) != 2 {
			t.Fatalf("results %v; problems %v", describeAll(results), checker.Problems)
		}

		if results[0].CP != top || results[0].Status != update.StatusRebuild ||
			!slices.Equal(results[0].RebuildReasons, []string{goBinding + " -> " + goNew + ":" + newGoSlot}) {
			t.Errorf("consumer %v, reasons %v", describe(results[0]), results[0].RebuildReasons)
		}

		if results[1].Status != test.want {
			t.Errorf("provider %v; want %v", describe(results[1]), test.want)
		}
	}
}

func TestReverseRebuildScope(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		prepare func(*portagetest.Tree)
		name    string
		want    int
	}{
		{prepare: func(tree *portagetest.Tree) {
			tree.Installed(top+"-1", "0", map[string]string{buildDeps: "dev-lang/go:0/1.26.2="})
		}, name: "already rebuilt", want: 1},
		{prepare: func(tree *portagetest.Tree) {
			tree.Installed(top+"-1", "0", map[string]string{buildDeps: "dev-lang/go:1/1.26.1="})
		}, name: "other slot", want: 1},
		{prepare: func(tree *portagetest.Tree) {
			tree.Installed(top+"-1", "0", map[string]string{buildDeps: "|| ( " + goBinding + " dev-lang/other )"})
			tree.Installed("dev-lang/other-1", "0", nil)
		}, name: "satisfied alternative", want: 1},
		{prepare: func(tree *portagetest.Tree) {
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, buildDeps: goSlot})
		}, name: "removed subscription", want: 1},
		{prepare: func(tree *portagetest.Tree) {
			tree.Installed("app-misc/unrelated-1", "0", nil)
			tree.Ebuild(portagetest.Main, "app-misc/unrelated-2", nil)
		}, name: "unrelated missing metadata", want: 2},
		{prepare: func(tree *portagetest.Tree) {
			tree.Installed("app-misc/unrelated-1", "0", map[string]string{buildDeps: "dev-lang/other:0/1="})
			tree.Installed("dev-lang/other-2", "0/2", nil)
			tree.Ebuild(portagetest.Main, "app-misc/unrelated-1", map[string]string{
				keywordsVar: stable, buildDeps: "dev-lang/other:=",
			})
		}, name: "unrelated stale binding", want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tree := reverseTree(t, true)
			test.prepare(tree)

			checker, results := check(t, tree, false, "go")
			if len(results) != test.want || len(checker.Problems) != 0 {
				t.Errorf("results %v; problems %v", describeAll(results), checker.Problems)
			}
		})
	}
}

func TestReverseRebuildDoesNotDuplicateExplicitConsumer(t *testing.T) {
	t.Parallel()

	_, results := check(t, reverseTree(t, true), false, "go", top)
	if len(results) != 2 || results[0].Status != update.StatusRebuild {
		t.Errorf("results %v", describeAll(results))
	}
}

func TestReverseRebuildAllowsConsumerUpgrade(t *testing.T) {
	t.Parallel()

	tree := reverseTree(t, true)
	tree.Ebuild(portagetest.Main, top+"-2", map[string]string{keywordsVar: stable, buildDeps: goSource})

	_, results := check(t, tree, false, "go")
	if len(results) != 2 || results[0].Status != update.StatusUpdate || len(results[0].RebuildReasons) != 1 {
		t.Errorf("results %v", describeAll(results))
	}
}

func TestReverseRebuildRespectsSelectedProviderVersion(t *testing.T) {
	t.Parallel()

	tree := reverseTree(t, false)

	for _, target := range []string{"=" + goOld, "go"} {
		if target == "go" {
			tree.File("/etc/portage/package.mask/test", "="+goNew+"\n")
		}

		_, results := check(t, tree, false, target)
		if len(results) != 1 || results[0].Status != update.StatusCurrent {
			t.Errorf("%s: results %v", target, describeAll(results))
		}
	}
}

func TestReverseRebuildRequiresSelectedProviderInCurrentEbuild(t *testing.T) {
	t.Parallel()

	tree := reverseTree(t, true)
	tree.Installed(top+"-1", "0", map[string]string{buildDeps: goBinding + " dev-lang/other:0/1="})
	tree.Installed("dev-lang/other-2", "0/2", nil)
	tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, buildDeps: "dev-lang/other:="})

	_, results := check(t, tree, false, "go")
	if len(results) != 1 {
		t.Errorf("results %v; unrelated stale binding must not pull the consumer in", describeAll(results))
	}
}

func TestCheckKeepsInstallationTargetsLimited(t *testing.T) {
	t.Parallel()

	tree := reverseTree(t, true)

	checker, err := update.New(t.Context(), tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	// Category rebuilds and revdep use Check to choose installable versions, not to expand their target lists.
	results, err := checker.Check(t.Context(), []string{"go"}, false)
	if err != nil || len(results) != 1 || results[0].CP != "dev-lang/go" {
		t.Fatalf("results %v, error %v; want only the requested compiler", describeAll(results), err)
	}

	targets, warnings := update.Installable(results)
	if len(targets) != 1 || len(warnings) != 0 {
		t.Errorf("installable %v, warnings %v", targets, warnings)
	}
}
