package update_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/update"
)

const (
	overlay        = "overlay"
	stable         = "amd64"
	testingKeyword = "~amd64"
	keywordsVar    = "KEYWORDS"
	slotVar        = "SLOT"
	slotted        = "slotted"
	slotOneCurrent = "current dev-lang/slotted:1 1.1 -> 1.1::gentoo"
	slotTwoUpdate  = "U dev-lang/slotted:2 2.0 -> 2.1::gentoo @world"
	world          = "@world"
	rdepend        = "RDEPEND"
	top            = "app-misc/top"
	topCurrent     = "current app-misc/top:0 1 -> 1::gentoo"
)

// system is a tree with one package for each status emerge --update can give.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Repo(overlay, "/var/db/repos/overlay", portagetest.Main)

	ebuild := func(repoName, cpv, slot, keywords string) {
		tree.Ebuild(repoName, cpv, map[string]string{slotVar: slot, keywordsVar: keywords})
	}

	// U, with a newer masked version.
	tree.Installed("app-misc/updated-1", "0", nil)
	ebuild(portagetest.Main, "app-misc/updated-1", "0", stable)
	ebuild(portagetest.Main, "app-misc/updated-2", "0", stable)
	ebuild(portagetest.Main, "app-misc/updated-3", "0", testingKeyword)

	// UD: the installed version is masked and an older one is visible.
	tree.Installed("app-misc/downgraded-2", "0", nil)
	ebuild(portagetest.Main, "app-misc/downgraded-1", "0", stable)
	ebuild(portagetest.Main, "app-misc/downgraded-2", "0", stable)
	tree.File("/etc/portage/package.mask/test", "=app-misc/downgraded-2\n=app-misc/gone-1\napp-misc/masked:5\n")

	// Two slots: 1 is current, 2 is updated, and 3 is a new slot.
	tree.Installed("dev-lang/slotted-1.1", "1", nil)
	tree.Installed("dev-lang/slotted-2.0", "2", nil)
	ebuild(portagetest.Main, "dev-lang/slotted-1.1", "1", stable)
	ebuild(portagetest.Main, "dev-lang/slotted-2.1", "2", stable)
	ebuild(portagetest.Main, "dev-lang/slotted-3.0", "3", stable)

	// Current, in a slot whose ebuild left the repositories, and installed but masked without replacement.
	tree.Installed("app-misc/current-1", "0", nil)
	ebuild(portagetest.Main, "app-misc/current-1", "0", stable)
	tree.Installed("app-misc/orphan-1", "0", nil)
	tree.Installed("app-misc/gone-1", "0", nil)
	ebuild(portagetest.Main, "app-misc/gone-1", "0", stable)

	// Between equal versions the overlay wins.
	tree.Installed("app-misc/both-1", "0", nil)
	ebuild(portagetest.Main, "app-misc/both-1", "0", stable)
	ebuild(portagetest.Main, "app-misc/both-1-r1", "0", stable)
	ebuild(overlay, "app-misc/both-1-r1", "0", stable)

	// Neither a newer installed slot whose ebuild is gone nor a masked one keeps an older slot out.
	tree.Installed("app-misc/legacy-5", "5", nil)
	ebuild(portagetest.Main, "app-misc/legacy-4", "4", stable)
	tree.Installed("app-misc/masked-5", "5", nil)
	ebuild(portagetest.Main, "app-misc/masked-4", "4", stable)

	// Not installed.
	ebuild(portagetest.Main, "app-misc/new-1", "0", stable)
	ebuild(portagetest.Main, "app-misc/hidden-1", "0", testingKeyword)

	tree.File("/var/lib/portage/world", "app-misc/updated\ndev-lang/slotted:2\n")
	tree.File("/var/db/repos/gentoo/profiles/base/packages", "*app-misc/current\n")

	return tree
}

func check(t *testing.T, tree *portagetest.Tree, deep bool, args ...string) (*update.Checker, []update.Result) {
	t.Helper()

	checker, err := update.New(t.Context(), tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	results, err := checker.CheckWithOptions(t.Context(), args, update.Options{
		Deep: deep, WithBdeps: true, IgnoreBuiltSlotOperatorDeps: false, IncludeReverseRebuilds: true,
		DynamicDeps: "",
	})
	if err != nil {
		t.Fatal(err)
	}

	return checker, results
}

// describe words a result as "status cp:slot installed -> best::repo @labels".
func describe(result update.Result) string {
	words := []string{result.Status.String(), result.CP + ":" + result.Slot}

	if result.Installed != nil {
		words = append(words, result.Installed.CPV.VR())
	}

	if result.Best != nil {
		words = append(words, "->", result.Best.CPV.VR()+"::"+result.Best.Repo.Name)
	}

	for _, label := range result.Labels {
		words = append(words, "@"+label)
	}

	return strings.Join(words, " ")
}

func describeAll(results []update.Result) []string {
	described := make([]string, 0, len(results))
	for _, result := range results {
		described = append(described, describe(result))
	}

	return described
}

func TestCheckEveryInstalledPackage(t *testing.T) {
	t.Parallel()

	checker, results := check(t, system(t), false)
	want := []string{
		"U app-misc/both:0 1 -> 1-r1::overlay",
		"current app-misc/current:0 1 -> 1::gentoo @system",
		"UD app-misc/downgraded:0 2 -> 1::gentoo",
		"unavailable app-misc/gone:0 1",
		"NS app-misc/legacy:4 -> 4::gentoo",
		"current app-misc/legacy:5 5",
		"NS app-misc/masked:4 -> 4::gentoo",
		"unavailable app-misc/masked:5 5",
		"current app-misc/orphan:0 1",
		"U app-misc/updated:0 1 -> 2::gentoo @world",
		slotOneCurrent,
		slotTwoUpdate,
		"NS dev-lang/slotted:3 -> 3.0::gentoo",
	}

	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if len(checker.Problems) > 0 || len(checker.Warnings) > 0 {
		t.Errorf("problems %v, warnings %v; want none", checker.Problems, checker.Warnings)
	}

	byCP := map[string]update.Result{}
	for _, result := range results {
		byCP[result.CP+":"+result.Slot] = result
	}

	if hidden := byCP["app-misc/updated:0"].Hidden; len(hidden) != 1 || hidden[0].Ebuild.CPV.VR() != "3" ||
		hidden[0].Masks[0].Kind != config.MaskKeywords {
		t.Errorf("hidden versions of updated %+v; want 3 masked by keyword", hidden)
	}

	if !byCP["app-misc/orphan:0"].NoEbuild || byCP["app-misc/current:0"].NoEbuild {
		t.Error("NoEbuild marks the wrong slots")
	}

	if masks := byCP["app-misc/gone:0"].InstalledMasks; len(masks) != 1 || masks[0].Kind != config.MaskPackage {
		t.Errorf("installed masks of gone %v; want its package.mask entry", masks)
	}
}

func TestCheckTargets(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tests := []struct {
		args []string
		want []string
	}{
		{args: []string{slotted}, want: []string{
			slotOneCurrent, slotTwoUpdate,
			"NS dev-lang/slotted:3 -> 3.0::gentoo",
		}},
		{args: []string{"dev-lang/slotted:2"}, want: []string{slotTwoUpdate}},
		{args: []string{"<dev-lang/slotted-2.1"}, want: []string{
			slotOneCurrent, "current dev-lang/slotted:2 2.0 @world",
		}},
		{args: []string{"app-misc/new", "app-misc/hidden"}, want: []string{
			"unavailable app-misc/hidden:", "N app-misc/new:0 -> 1::gentoo",
		}},
		{args: []string{world}, want: []string{
			"current app-misc/current:0 1 -> 1::gentoo @system", "U app-misc/updated:0 1 -> 2::gentoo @world",
			slotTwoUpdate,
		}},
	}

	for _, test := range tests {
		_, results := check(t, tree, false, test.args...)
		if got := describeAll(results); !slices.Equal(got, test.want) {
			t.Errorf("%v:\n%s\nwant\n%s", test.args, strings.Join(got, "\n"), strings.Join(test.want, "\n"))
		}
	}
}

func TestNameWithoutCategoryIsTheWholeName(t *testing.T) {
	t.Parallel()

	// A name that extends another one with a dash names its own package, not a version of the shorter one, as
	// emerge's cpv_expand looks the name up whole.
	tree := portagetest.New(t)
	tree.Installed("dev-lang/python-3.12.4", "3.12", nil)
	tree.Installed("dev-lang/python-exec-2.4.10", "2", nil)
	tree.Ebuild(portagetest.Main, "dev-lang/python-exec-2.4.10", map[string]string{slotVar: "2", keywordsVar: stable})

	want := []string{"current dev-lang/python-exec:2 2.4.10 -> 2.4.10::gentoo"}

	for _, arg := range []string{"python-exec", ">=python-exec-2.4", "python-exec:2"} {
		_, results := check(t, tree, false, arg)
		if got := describeAll(results); !slices.Equal(got, want) {
			t.Errorf("%s: %q; want python-exec alone", arg, got)
		}
	}
}

func TestCheckRejectsUnknownTargets(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.Installed("dev-util/slotted-1", "0", nil)

	checker, err := update.New(t.Context(), tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"unknown"}, {slotted}, {"@unknown"}, {"dev-lang/"}} {
		_, err = checker.Check(t.Context(), args, false)
		if err == nil {
			t.Errorf("Check(%v) succeeded; want an error", args)
		}
	}

	_, err = checker.Check(t.Context(), []string{slotted}, false)
	if !errors.Is(err, update.ErrNoMatch) {
		t.Errorf("ambiguous name: %v; want ErrNoMatch", err)
	}
}

func TestCheckDeep(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	ebuild := func(cpv string) {
		tree.Ebuild(portagetest.Main, cpv, map[string]string{keywordsVar: stable})
	}

	depends := map[string]string{
		rdepend:   "app-misc/lib || ( app-misc/alt-none app-misc/alt-a app-misc/alt-b ) !app-misc/blocked",
		buildDeps: "dev-util/tool", "DEPEND": "x? ( app-misc/off ) !y? ( app-misc/lib )", keywordsVar: stable,
	}
	tree.Ebuild(portagetest.Main, "app-misc/top-1", depends)

	depends["PDEPEND"], depends["USE"] = "app-misc/broken )", "y"
	tree.Installed("app-misc/top-1", "0", depends)
	tree.Installed("app-misc/lib-1", "0", map[string]string{rdepend: ">=app-misc/leaf-1"})
	tree.Ebuild(portagetest.Main, "app-misc/lib-1", map[string]string{
		keywordsVar: stable, rdepend: ">=app-misc/leaf-1",
	})
	tree.Installed("app-misc/leaf-1", "0", nil)
	tree.Installed("app-misc/alt-a-1", "0", nil)
	tree.Installed("app-misc/alt-b-1", "0", nil)
	tree.Installed("app-misc/blocked-1", "0", nil)
	tree.Installed("app-misc/off-1", "0", nil)
	tree.Installed("dev-util/tool-1", "0", nil)

	for _, cpv := range []string{
		"app-misc/leaf-2", "app-misc/alt-a-2", "app-misc/alt-b-2", "app-misc/blocked-2", "app-misc/off-2", "dev-util/tool-1",
	} {
		ebuild(cpv)
	}

	checker, results := check(t, tree, true, top)

	reached := make([]string, 0, len(results))
	for _, result := range results {
		reached = append(reached, describe(result))

		if result.Deep == (result.CP == top) {
			t.Errorf("%s: Deep = %v", result.CP, result.Deep)
		}
	}

	want := []string{
		"U app-misc/alt-a:0 1 -> 2::gentoo", "U app-misc/leaf:0 1 -> 2::gentoo",
		"current app-misc/lib:0 1 -> 1::gentoo", topCurrent,
		"current dev-util/tool:0 1 -> 1::gentoo",
	}

	if !slices.Equal(reached, want) {
		t.Errorf("deep results\n%s\nwant\n%s", strings.Join(reached, "\n"), strings.Join(want, "\n"))
	}

	if len(checker.Problems) != 1 || !strings.Contains(checker.Problems[0], "PDEPEND") {
		t.Errorf("problems %v; want the broken PDEPEND", checker.Problems)
	}
}

func TestCheckDeepFollowsTheAlternativeThatEmergeTakes(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ dep, want string }{
		// The blocker of an installed package does not rule its alternative out.
		{dep: "|| ( ( app-misc/alt-a !app-misc/blocked ) app-misc/alt-b )", want: "app-misc/alt-a"},
		// Without y, the first alternative asks for nothing, and Portage drops it.
		{dep: "|| ( x? ( y? ( app-misc/alt-a ) ) app-misc/alt-b )", want: "app-misc/alt-b"},
	} {
		tree := portagetest.New(t)
		tree.Installed(top+"-1", "0", map[string]string{rdepend: test.dep, "USE": "x"})

		for _, cp := range []string{"app-misc/alt-a", "app-misc/alt-b", "app-misc/blocked"} {
			tree.Installed(cp+"-1", "0", nil)
		}

		_, results := check(t, tree, true, top)
		if len(results) != 2 || results[0].CP != test.want {
			t.Errorf("%s: deep results %q; want %s", test.dep, describeAll(results), test.want)
		}
	}
}

func TestCheckDeepGoesPastASubSlotThatAnUpdateLeftBehind(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	// app-misc/top was built against the sub-slot 77 of icu, which an update of icu alone left behind: emerge
	// rebuilds it against the icu that it chooses in the slot, through the ":=" of its ebuild, and updates icu. A
	// sub-slot named without "=" is a dependency of its own, which no installed version satisfies.
	tree.Installed(top+"-1", "0", map[string]string{rdepend: "dev-libs/icu:0/77= app-misc/pinned:0/1"})
	tree.Installed("dev-libs/icu-78", "0/78", nil)
	tree.Installed("app-misc/pinned-2", "0/2", nil)
	tree.Ebuild(portagetest.Main, top+"-1", map[string]string{
		keywordsVar: stable, rdepend: "dev-libs/icu:= app-misc/pinned:0/1",
	})
	tree.Ebuild(portagetest.Main, "dev-libs/icu-79", map[string]string{keywordsVar: stable, slotVar: "0/79"})
	tree.Ebuild(portagetest.Main, "app-misc/pinned-3", map[string]string{keywordsVar: stable, slotVar: "0/3"})

	_, results := check(t, tree, true, top)

	want := []string{"R app-misc/top:0 1 -> 1::gentoo", "U dev-libs/icu:0 78 -> 79::gentoo"}
	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("deep results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCheckTakesOnePackageForAnAtomOfASetOrADependency(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	// Two slots of a compiler are installed, each with an update, and an old kernel whose slot has no ebuild left.
	depends := map[string]string{buildDeps: "sys-devel/cc", keywordsVar: stable}
	tree.Installed("app-misc/top-1", "0", depends)
	tree.Installed("sys-devel/cc-15.1", "15", nil)
	tree.Installed("sys-devel/cc-16.1", "16", nil)
	tree.Installed("sys-kernel/sources-6.1", "6.1", nil)
	tree.Ebuild(portagetest.Main, "app-misc/top-1", depends)
	tree.Ebuild(portagetest.Main, "sys-devel/cc-15.2", map[string]string{keywordsVar: stable, slotVar: "15"})
	tree.Ebuild(portagetest.Main, "sys-devel/cc-16.2", map[string]string{keywordsVar: stable, slotVar: "16"})
	tree.Ebuild(portagetest.Main, "sys-kernel/sources-6.6", map[string]string{keywordsVar: stable, slotVar: "6.6"})
	tree.File("/var/lib/portage/world", "sys-devel/cc\nsys-kernel/sources\n")

	const newest = "U sys-devel/cc:16 16.1 -> 16.2::gentoo @world"

	// emerge satisfies an atom of a dependency or a set with one package: the highest installed version, or a new
	// slot. Only an atom of its command line matches every installed slot.
	for _, test := range []struct {
		args []string
		want []string
		deep bool
	}{
		{args: []string{top}, deep: true, want: []string{
			topCurrent, newest,
		}},
		{args: []string{world}, deep: false, want: []string{
			newest, "NS sys-kernel/sources:6.6 -> 6.6::gentoo @world",
		}},
		{args: []string{"sys-devel/cc"}, deep: false, want: []string{
			"U sys-devel/cc:15 15.1 -> 15.2::gentoo @world", newest,
		}},
	} {
		_, results := check(t, tree, test.deep, test.args...)

		reached := make([]string, 0, len(results))
		for _, result := range results {
			reached = append(reached, describe(result))
		}

		if !slices.Equal(reached, test.want) {
			t.Errorf("%v: results\n%s\nwant\n%s", test.args, strings.Join(reached, "\n"), strings.Join(test.want, "\n"))
		}
	}
}

func TestCheckLeavesAnInstalledVersionThatEmergeWouldNotChoose(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	// The newest slot of two is masked now, and the ebuilds of that of three are gone: once a visible ebuild matches
	// an atom, emerge leaves out such an installed version, and updates the older slot.
	depends := map[string]string{rdepend: "app-misc/two app-misc/three", keywordsVar: stable}
	tree.Installed("app-misc/top-1", "0", depends)
	tree.Ebuild(portagetest.Main, "app-misc/top-1", depends)

	for _, name := range []string{"two", "three"} {
		tree.Installed("app-misc/"+name+"-1.5", "1", nil)
		tree.Installed("app-misc/"+name+"-2.0", "2", nil)
		tree.Ebuild(portagetest.Main, "app-misc/"+name+"-1.6", map[string]string{slotVar: "1", keywordsVar: stable})
	}

	tree.Ebuild(portagetest.Main, "app-misc/two-1.5", map[string]string{slotVar: "1", keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/two-2.0", map[string]string{slotVar: "2", keywordsVar: stable})
	tree.File("/etc/portage/package.mask/two", "app-misc/two:2\n")
	tree.File("/var/lib/portage/world", "app-misc/two\napp-misc/three\n")

	three, two := "U app-misc/three:1 1.5 -> 1.6::gentoo @world", "U app-misc/two:1 1.5 -> 1.6::gentoo @world"

	for _, test := range []struct {
		args []string
		want []string
		deep bool
	}{
		{args: []string{world}, deep: false, want: []string{three, two}},
		{args: []string{top}, deep: true, want: []string{three, topCurrent, two}},
	} {
		_, results := check(t, tree, test.deep, test.args...)
		if got := describeAll(results); !slices.Equal(got, test.want) {
			t.Errorf("%v: results\n%s\nwant\n%s", test.args, strings.Join(got, "\n"), strings.Join(test.want, "\n"))
		}
	}
}

func TestCheckDeepFollowsTheVersionThatEmergeChooses(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	// The newest slot of two is masked: emerge updates the older one, and goes deep from its dependencies.
	tree.Installed("app-misc/two-1.5", "1", map[string]string{rdepend: "app-misc/depone"})
	tree.Installed("app-misc/two-2.0", "2", map[string]string{rdepend: "app-misc/deptwo"})
	tree.Ebuild(portagetest.Main, "app-misc/two-1.6", map[string]string{slotVar: "1", keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/two-2.0", map[string]string{
		slotVar: "2", keywordsVar: stable, rdepend: "app-misc/deptwo",
	})
	tree.File("/etc/portage/package.mask/two", "app-misc/two:2\n")
	tree.File("/var/lib/portage/world", "app-misc/two\n")

	for _, name := range []string{"depone", "deptwo"} {
		tree.Installed("app-misc/"+name+"-1", "0", nil)
		tree.Ebuild(portagetest.Main, "app-misc/"+name+"-1", map[string]string{keywordsVar: stable})
	}

	_, results := check(t, tree, true, world)

	want := []string{"current app-misc/depone:0 1 -> 1::gentoo", "U app-misc/two:1 1.5 -> 1.6::gentoo @world"}
	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("deep results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCheckReportsMetadataProblems(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Installed("app-misc/foo-1", "0", nil)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", nil)
	tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{
		keywordsVar: stable, "_md5_": portagetest.StaleDigest,
	})

	checker, results := check(t, tree, false)
	if got := describeAll(results); !slices.Equal(got, []string{"U app-misc/foo:0 1 -> 2::gentoo"}) {
		t.Errorf("results %v; want the update from the stale entry", got)
	}

	if len(checker.Problems) != 2 {
		t.Errorf("problems %v; want the missing and the stale entry", checker.Problems)
	}

	if len(results) != 1 || !results[0].Unread {
		t.Errorf("results %+v; want the package told as unread", results)
	}
}

func TestWorldWarning(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/var/lib/portage/world", "")

	err := os.Chmod(filepath.Join(tree.Dir, "var", "lib", "portage", "world"), 0)
	if err != nil {
		t.Fatal(err)
	}

	checker, err := update.New(t.Context(), tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	_, err = tree.Root().ReadFile("/var/lib/portage/world")
	if err == nil {
		t.Skip("running as root: the world file stays readable")
	}

	if len(checker.Warnings) != 1 {
		t.Errorf("warnings %v; want one for the unreadable world file", checker.Warnings)
	}
}

func TestStatus(t *testing.T) {
	t.Parallel()

	for status, pending := range map[update.Status]bool{
		update.StatusCurrent: false, update.StatusUpdate: true, update.StatusDowngrade: true,
		update.StatusNewSlot: true, update.StatusNew: true, update.StatusUnavailable: false,
		update.StatusRebuild: true,
	} {
		if status.Pending() != pending {
			t.Errorf("%v.Pending() = %v", status, !pending)
		}
	}

	if got := update.Status(0).String(); got != "status(0)" {
		t.Errorf("Status(0) = %q", got)
	}
}

// BenchmarkCheck checks every installed package of a system with 500, each with four ebuilds, as glus emerge and
// glus doctor do.
func BenchmarkCheck(b *testing.B) {
	tree := portagetest.New(b)

	for pkg := range 500 {
		cp := fmt.Sprintf("app-misc/package%03d", pkg)
		tree.Installed(cp+"-1", "0", nil)

		for version := 1; version <= 4; version++ {
			tree.Ebuild(portagetest.Main, fmt.Sprintf("%s-%d", cp, version), map[string]string{keywordsVar: stable})
		}
	}

	root := tree.Root()

	for b.Loop() {
		checker, err := update.New(b.Context(), root)
		if err != nil {
			b.Fatal(err)
		}

		results, err := checker.Check(b.Context(), nil, false)
		if err != nil || len(results) != 500 || len(checker.Problems) > 0 {
			b.Fatalf("%d results, problems %q, %v", len(results), checker.Problems, err)
		}
	}
}

// TestCheckReplacesAVersionWhoseEbuildIsGoneOrMasked has installed versions that no mask of an installed package
// reaches, but whose own ebuild left the repository, or lost the keywords that the system accepts. Once another
// ebuild is visible, emerge --update puts it in their place, though it is older, in their slot or in another one.
func TestCheckReplacesAVersionWhoseEbuildIsGoneOrMasked(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	for cpv, slot := range map[string]string{"app-misc/gone-5": "0", "app-misc/slot-5": "5", "app-misc/tested-5": "0"} {
		tree.Installed(cpv, slot, nil)
	}

	tree.Ebuild(portagetest.Main, "app-misc/gone-4", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/slot-4", map[string]string{keywordsVar: stable, slotVar: "4"})
	tree.Ebuild(portagetest.Main, "app-misc/tested-4", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/tested-5", map[string]string{keywordsVar: testingKeyword})
	tree.File("/var/lib/portage/world", "app-misc/gone\napp-misc/slot\napp-misc/tested\n")

	_, results := check(t, tree, false, world)

	want := []string{
		"UD app-misc/gone:0 5 -> 4::gentoo @world",
		"NS app-misc/slot:4 -> 4::gentoo @world",
		"UD app-misc/tested:0 5 -> 4::gentoo @world",
	}
	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestCheckKeepsAVersionWhoseEbuildCannotBeJudged has an installed version whose ebuild is there without metadata,
// which emerge regenerates: nothing tells that emerge would replace it with an older one.
func TestCheckKeepsAVersionWhoseEbuildCannotBeJudged(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Installed("app-misc/unread-5", "0", nil)
	tree.Ebuild(portagetest.Main, "app-misc/unread-4", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/unread-5", nil)

	checker, results := check(t, tree, false)

	want := []string{"current app-misc/unread:0 5 -> 4::gentoo"}
	if got := describeAll(results); !slices.Equal(got, want) || len(checker.Problems) == 0 {
		t.Errorf("results %q, problems %q; want %q and a problem", got, checker.Problems, want)
	}
}

// TestCheckTakesANewSlotThatALimitedAtomAllows has an atom that leaves out the newest installed slot, as one that keeps
// a server below a version: emerge installs the newest slot that the atom allows, whatever else is installed.
func TestCheckTakesANewSlotThatALimitedAtomAllows(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	for _, slot := range []string{"1", "3"} {
		tree.Installed("app-misc/server-"+slot, slot, nil)
	}

	for _, slot := range []string{"1", "2", "3"} {
		tree.Ebuild(portagetest.Main, "app-misc/server-"+slot, map[string]string{keywordsVar: stable, slotVar: slot})
	}

	_, results := check(t, tree, false, "<app-misc/server-3")

	want := []string{"current app-misc/server:1 1 -> 1::gentoo", "NS app-misc/server:2 -> 2::gentoo"}
	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestCheckDeepTakesTheNewSlotOfADependency has a dependency without a slot on a package with a newer slot, as that
// of virtual/linux-sources on the kernel sources: emerge --update --deep installs the new slot for it, and
// updates the installed one only for a dependency that names it, even when @world takes the new one.
func TestCheckDeepTakesTheNewSlotOfADependency(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	depends := map[string]string{rdepend: "|| ( app-misc/any app-misc/none ) app-misc/one:1", keywordsVar: stable}
	tree.Installed(top+"-1", "0", depends)
	tree.Ebuild(portagetest.Main, top+"-1", depends)
	tree.File("/var/lib/portage/world", top+"\napp-misc/one\n")

	for _, cp := range []string{"app-misc/any", "app-misc/one"} {
		tree.Installed(cp+"-1.0", "1", nil)
		tree.Ebuild(portagetest.Main, cp+"-1.1", map[string]string{keywordsVar: stable, slotVar: "1"})
		tree.Ebuild(portagetest.Main, cp+"-2.0", map[string]string{keywordsVar: stable, slotVar: "2"})
	}

	_, results := check(t, tree, true, world)

	want := []string{
		"NS app-misc/any:2 -> 2.0::gentoo deep",
		"U app-misc/one:1 1.0 -> 1.1::gentoo @world deep", "NS app-misc/one:2 -> 2.0::gentoo @world",
		topCurrent + " @world",
	}

	got := describeAll(results)
	for index, result := range results {
		if result.Deep {
			got[index] += " deep"
		}
	}

	if !slices.Equal(got, want) {
		t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestCheckLeavesWhatTheProfileProvides has a package of world, and a dependency, that package.provided lists: the
// administrator installs them by hand. emerge does not merge them, and says so for the one of world, so neither is
// something to install. A version that is not provided still is, and so is all that a profile of EAPI 7, which has no
// such file, would provide.
func TestCheckLeavesWhatTheProfileProvides(t *testing.T) {
	t.Parallel()

	const provided = "/etc/portage/profile/package.provided"

	tree := portagetest.New(t)
	depends := map[string]string{rdepend: "app-misc/lib", keywordsVar: stable}
	tree.Installed(top+"-1", "0", depends)
	tree.Installed("app-misc/lib-1", "0", nil)
	tree.Ebuild(portagetest.Main, top+"-1", depends)

	for _, cp := range []string{"app-misc/hand", "app-misc/lib", "app-misc/newer"} {
		tree.Ebuild(portagetest.Main, cp+"-2", map[string]string{keywordsVar: stable})
	}

	tree.File(provided, "app-misc/hand-2\napp-misc/newer-1\napp-misc/gone-1\n-app-misc/gone-1\napp-misc/lib-2\n")
	tree.File("/var/lib/portage/world", top+"\napp-misc/hand:0\n>=app-misc/newer-2\n")

	checker, results := check(t, tree, true, world)

	want := []string{"N app-misc/newer:0 -> 2::gentoo @world", topCurrent + " @world"}
	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if warnings := strings.Join(checker.Warnings, "\n"); !strings.Contains(warnings, "app-misc/hand:0") {
		t.Errorf("warnings %q; want the package of world that is not checked", warnings)
	}

	tree.File("/etc/portage/profile/eapi", "7\n")

	_, results = check(t, tree, false, "app-misc/hand")
	if got := describeAll(results); !slices.Equal(got, []string{"N app-misc/hand:0 -> 2::gentoo @world"}) {
		t.Errorf("with a profile of EAPI 7: %q; want app-misc/hand new", got)
	}
}

// The letters are those that emerge --pretend --update shows for each atom on this tree.
func TestCheckTargetInstalledInAnotherVersion(t *testing.T) {
	t.Parallel()

	const foo, lang = "app-misc/foo-", "dev-lang/lang-"

	tree := portagetest.New(t)
	tree.Repo(overlay, "/var/db/repos/overlay", portagetest.Main)
	tree.Installed(foo+"2", "0", map[string]string{"repository": portagetest.Main})
	tree.Installed(lang+"2", "2", nil)
	tree.Ebuild(overlay, foo+"2", map[string]string{keywordsVar: stable})

	for _, version := range []string{"1", "2", "3"} {
		tree.Ebuild(portagetest.Main, foo+version, map[string]string{keywordsVar: stable})
		tree.Ebuild(portagetest.Main, lang+version, map[string]string{slotVar: version, keywordsVar: stable})
	}

	tree.File("/var/lib/portage/world", ">=app-misc/foo-3\n")

	for target, want := range map[string]string{
		"=app-misc/foo-3":          "U app-misc/foo:0 2 -> 3::gentoo @world",
		"<app-misc/foo-2":          "UD app-misc/foo:0 2 -> 1::gentoo",
		"=app-misc/foo-2::overlay": "R app-misc/foo:0 2 -> 2::overlay",
		"dev-lang/lang:3":          "NS dev-lang/lang:3 -> 3::gentoo",
		"=dev-lang/lang-1":         "NS dev-lang/lang:1 -> 1::gentoo",
		world:                      "U app-misc/foo:0 2 -> 3::gentoo @world",
	} {
		_, results := check(t, tree, false, target)
		if got := describeAll(results); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q; want %q", target, got, want)
		}
	}
}

// Portage's backtrack_depgraph installs the same on these trees: the lib that world names is in its graph already.
func TestCheckDeepKeepsTheSlotThatWorldNames(t *testing.T) {
	t.Parallel()

	const (
		lib     = "app-misc/lib"
		current = "current app-misc/lib:1 5 @world"
		updated = "U app-misc/lib:0 1 -> 3::gentoo"
	)

	for name, test := range map[string]struct {
		world string
		held  string
		want  []string
	}{
		"slot in world":    {world: lib + ":1\n", held: "5", want: []string{current}},
		"version in world": {world: ">=" + lib + "-4\n", held: "5", want: []string{current}},
		"not in world":     {world: "", held: "5", want: []string{updated}},
		"newer ebuild":     {world: lib + ":1\n", held: "2", want: []string{updated, "current app-misc/lib:1 2 @world"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := portagetest.New(t)
			tree.Installed(top+"-1", "0", map[string]string{rdepend: lib})
			tree.Installed(lib+"-1", "0", nil)
			tree.Installed(lib+"-"+test.held, "1", nil)
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, rdepend: lib})
			tree.Ebuild(portagetest.Main, lib+"-1", map[string]string{keywordsVar: stable})
			tree.Ebuild(portagetest.Main, lib+"-3", map[string]string{keywordsVar: stable})
			tree.File("/var/lib/portage/world", top+"\n"+test.world)

			_, results := check(t, tree, true, world)

			want := slices.Concat(test.want, []string{topCurrent + " @world"})
			if got := describeAll(results); !slices.Equal(got, want) {
				t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// World asks for a version, not for the slot that is installed: emerge installs the new slot, and the dependency takes
// it too.
func TestCheckDeepLeavesTheSlotThatAVersionInWorldLeaves(t *testing.T) {
	t.Parallel()

	const lib = "app-misc/lib"

	tree := portagetest.New(t)
	tree.Installed(top+"-1", "0", map[string]string{rdepend: lib})
	tree.Installed(lib+"-4", "0", nil)
	tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, rdepend: lib})
	tree.Ebuild(portagetest.Main, lib+"-2", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, lib+"-3", map[string]string{slotVar: "2", keywordsVar: stable})
	tree.File("/var/lib/portage/world", ">="+lib+"-2\n"+top+"\n")

	_, results := check(t, tree, true, world)

	want := []string{"NS app-misc/lib:2 -> 3::gentoo @world", topCurrent + " @world"}
	if got := describeAll(results); !slices.Equal(got, want) {
		t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Portage's backtrack_depgraph installs the same on these trees with --deep --with-bdeps=y, and one of the group, which
// glus emerge does not choose.
func TestCheckDeepListsTheDependenciesThatAreNotInstalled(t *testing.T) {
	t.Parallel()

	const (
		dep     = "app-misc/dep"
		added   = "N app-misc/dep:0 -> 2::gentoo"
		current = topCurrent + " @world"
		newer   = ">=" + dep + "-2"
		group   = "|| ( " + dep + " app-misc/other )"
	)

	for name, test := range map[string]struct {
		variable  string
		atom      string
		installed string
		newTop    string
		ebuild    string
		want      []string
	}{
		"removed":               {rdepend, dep, "", "", dep, []string{added, current}},
		"build dependency":      {buildDeps, dep, "", "", dep, []string{added, current}},
		"too old":               {rdepend, newer, "1", "", newer, []string{"U app-misc/dep:0 1 -> 2::gentoo", current}},
		"no visible ebuild":     {rdepend, ">=" + dep + "-3", "", "", ">=" + dep + "-3", []string{current}},
		"in a group":            {rdepend, group, "", "", group, []string{current}},
		"no more in the ebuild": {rdepend, dep, "", "", "", []string{current}},
		"new in the ebuild":     {rdepend, "", "", "", dep, []string{added, current}},
		"of a slot that world leaves": {
			rdepend, dep, "", "1", dep, []string{"NS app-misc/top:1 -> 2::gentoo @world"},
		},
		"of a replaced one": {rdepend, dep, "", "0", dep, []string{"U app-misc/top:0 1 -> 2::gentoo @world"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := portagetest.New(t)
			tree.Installed(top+"-1", "0", map[string]string{
				test.variable: test.atom, "repository": portagetest.Main,
			})
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, test.variable: test.ebuild})
			tree.Ebuild(portagetest.Main, dep+"-1", map[string]string{keywordsVar: stable})
			tree.Ebuild(portagetest.Main, dep+"-2", map[string]string{keywordsVar: stable})
			tree.Ebuild(portagetest.Main, dep+"-3", map[string]string{keywordsVar: testingKeyword})
			tree.File("/var/lib/portage/world", top+"\n")

			if test.installed != "" {
				tree.Installed(dep+"-"+test.installed, "0", nil)
			}

			if test.newTop != "" {
				tree.Ebuild(portagetest.Main, top+"-2", map[string]string{slotVar: test.newTop, keywordsVar: stable})
			}

			_, results := check(t, tree, true, world)
			if got := describeAll(results); !slices.Equal(got, test.want) {
				t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

// Portage's backtrack_depgraph installs the same on these trees: the new version takes the slot of one that the atom
// leaves out, though another slot satisfies it.
func TestCheckReplacesTheVersionThatTheAtomLeavesOut(t *testing.T) {
	t.Parallel()

	const (
		lib   = "app-misc/lib"
		newer = ">=" + lib + "-2"
	)

	for name, test := range map[string]struct {
		installed [2]string
		ebuild    string
		atom      string
		world     string
		want      []string
	}{
		"in world": {
			[2]string{"1", "2"}, "4", "", newer, []string{"U app-misc/lib:0 1 -> 4::gentoo @world"},
		},
		"of a dependency": {
			[2]string{"1", "2"}, "4", newer, top, []string{"U app-misc/lib:0 1 -> 4::gentoo", topCurrent + " @world"},
		},
		"older": {
			[2]string{"5", "2"}, "3", "", "<" + lib + "-4", []string{"UD app-misc/lib:0 5 -> 3::gentoo @world"},
		},
		"other slot newer": {
			[2]string{"1", "5"}, "4", "", newer, []string{"current app-misc/lib:1 5 -> 5::gentoo @world"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := portagetest.New(t)
			tree.Installed(top+"-1", "0", map[string]string{rdepend: test.atom})
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{keywordsVar: stable, rdepend: test.atom})

			for slot, version := range test.installed {
				values := map[string]string{slotVar: strconv.Itoa(slot), keywordsVar: stable}
				tree.Installed(lib+"-"+version, values[slotVar], nil)
				tree.Ebuild(portagetest.Main, lib+"-"+version, values)
			}

			tree.Ebuild(portagetest.Main, lib+"-"+test.ebuild, map[string]string{keywordsVar: stable})
			tree.File("/var/lib/portage/world", test.world+"\n")

			_, results := check(t, tree, true, world)
			if got := describeAll(results); !slices.Equal(got, test.want) {
				t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

// The ebuild of the installed version changed after the installation. Portage's backtrack_depgraph installs the same on
// these trees: it follows what the ebuild names now, and the recorded sub-slots.
// The members of the group, one for each Python, ask for a package that is not installed since the ebuild changed:
// whichever emerge takes, it needs what all of them ask for. The updates are those of emerge.
func TestCheckDeepFollowsWhatEveryMemberOfAGroupAsksFor(t *testing.T) {
	t.Parallel()

	const (
		libA, libB = "app-misc/a", "app-misc/b"
		added      = "app-misc/new"
		current    = "current app-misc/top:0 1 -> 1::gentoo @world"
		updateA    = "U app-misc/a:0 1 -> 2::gentoo"
		updateB    = "U app-misc/b:0 1 -> 2::gentoo"
	)

	for name, test := range map[string]struct {
		group string
		want  []string
	}{
		"in every member": {
			"( " + libA + " " + added + " ) ( " + libB + " " + libA + " " + added + " )", []string{updateA, current},
		},
		"in a nested group": {
			"( " + added + " || ( " + libA + " " + libB + " ) ) ( " + libA + " " + added + " )", []string{updateA, current},
		},
		"in one member":     {added + " ( " + libA + " " + added + " )", []string{current}},
		"of a complete one": {"( " + libA + " " + added + " ) " + libB, []string{updateB, current}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := portagetest.New(t)
			tree.Installed(top+"-1", "0", nil)
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{
				keywordsVar: stable, rdepend: "|| ( " + test.group + " )",
			})
			tree.Ebuild(portagetest.Main, added+"-1", map[string]string{keywordsVar: stable})

			for _, lib := range []string{libA, libB} {
				tree.Installed(lib+"-1", "0", nil)
				tree.Ebuild(portagetest.Main, lib+"-2", map[string]string{keywordsVar: stable})
			}

			tree.File("/var/lib/portage/world", top+"\n")

			_, results := check(t, tree, true, world)
			if got := describeAll(results); !slices.Equal(got, test.want) {
				t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

func TestCheckDeepFollowsTheDependenciesThatTheEbuildNames(t *testing.T) {
	t.Parallel()

	const (
		lib     = "app-misc/lib"
		binding = lib + ":0/0="
		current = "current app-misc/top:0 1 @world"
		updated = "U app-misc/lib:0 1 -> 2::gentoo"
	)

	for name, test := range map[string]struct {
		recorded, ebuild string
		want             []string
	}{
		"new":                  {"", lib + ":0", []string{updated, current}},
		"dropped":              {lib + ":0", "", []string{current}},
		"of a disabled flag":   {"", "x? ( " + lib + ":0 )", []string{current}},
		"of the installed one": {binding, lib + ":=", []string{updated, current}},
		"dropped sub-slot":     {binding, "", []string{updated, current}},
		"in a group": {
			binding, "|| ( app-misc/none " + lib + ":= )", []string{updated, "NS app-misc/lib:1 -> 3::gentoo", current},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := portagetest.New(t)
			tree.Installed(top+"-1", "0", map[string]string{rdepend: test.recorded})
			tree.Installed(lib+"-1", "0", nil)
			// A masked ebuild still tells the dependencies, and emerge cannot rebuild the package with it for slot 1 of lib.
			tree.Ebuild(portagetest.Main, top+"-1", map[string]string{
				keywordsVar: testingKeyword, rdepend: test.ebuild,
			})
			tree.Ebuild(portagetest.Main, lib+"-2", map[string]string{keywordsVar: stable})
			tree.Ebuild(portagetest.Main, lib+"-3", map[string]string{keywordsVar: stable, slotVar: "1"})
			tree.File("/var/lib/portage/world", top+"\n")

			_, results := check(t, tree, true, world)
			if got := describeAll(results); !slices.Equal(got, test.want) {
				t.Errorf("results\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

func TestCheckDeepDoesNotRequireUnsatisfiedAlternativeWithBuiltSubSlot(t *testing.T) {
	t.Parallel()

	const dep = "app-misc/lib"

	tree := portagetest.New(t)
	tree.Installed(top+"-1", "0", map[string]string{
		rdepend: "|| ( " + dep + ":0/0= app-misc/alt )",
	})
	tree.Installed("app-misc/alt-1", "0", nil)
	tree.Ebuild(portagetest.Main, top+"-1", map[string]string{
		keywordsVar: stable, rdepend: "|| ( " + dep + ":= app-misc/alt )",
	})
	tree.Ebuild(portagetest.Main, dep+"-1", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/alt-1", map[string]string{keywordsVar: stable})

	checker, err := update.New(t.Context(), tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	results, err := checker.CheckWithOptions(t.Context(), []string{top}, update.Options{
		Deep:                        true,
		WithBdeps:                   true,
		DynamicDeps:                 "y",
		IgnoreBuiltSlotOperatorDeps: false,
		IncludeReverseRebuilds:      false,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, result := range results {
		if result.CP == dep {
			t.Fatalf("unexpected dependency on unsatisfied alternative: %v", describeAll(results))
		}
	}
}
