package updatecmd

import (
	"slices"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
)

const (
	rebuildFlag  = "--rebuild"
	rubyCategory = "dev-ruby"
)

// rubyTree gives the fixture a system with packages of dev-ruby and dev-python to rebuild, one whose ebuild has
// no metadata yet, which emerge regenerates, and two that cannot be rebuilt: one whose ebuild left the
// repository, and one whose versions are all masked.
func rubyTree(t *testing.T, fix *fixture) {
	t.Helper()

	tree := portagetest.New(t)
	stable := func(slot string) map[string]string { return map[string]string{"SLOT": slot, "KEYWORDS": "amd64"} }

	for _, installed := range []struct{ cpv, slot, ebuild string }{
		{"dev-ruby/rake-13.0", "0", "dev-ruby/rake-13.1"},
		{"dev-ruby/rack-2.2", "2.2", "dev-ruby/rack-2.2"},
		{"dev-ruby/rack-3.1", "3.1", "dev-ruby/rack-3.1"},
		{"dev-python/six-1.17", "0", "dev-python/six-1.17"},
		{"app-misc/other-1", "0", "app-misc/other-1"},
	} {
		tree.Installed(installed.cpv, installed.slot, nil)
		tree.Ebuild(portagetest.Main, installed.ebuild, stable(installed.slot))
	}

	tree.Installed("dev-ruby/gone-1", "0", nil)
	tree.Installed("dev-ruby/fresh-1", "0", nil)
	tree.Ebuild(portagetest.Main, "dev-ruby/fresh-1", nil)
	tree.Installed("dev-ruby/testing-1", "0", nil)
	tree.Ebuild(portagetest.Main, "dev-ruby/testing-1", map[string]string{"SLOT": "0", "KEYWORDS": "~amd64"})

	fix.sys.root = tree.Dir
}

func TestRebuildBuildsTheInstalledSlotsOfTheCategories(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "clean: true\nlive: true\ngo: true\nhooks:\n  before_sync: emaint\n")
	rubyTree(t, fix)

	got := fix.run(t, planFlag, colorOff, rebuildFlag, " dev-ruby  dev-python ")
	assertStatus(t, got, 0)

	steps := planned(got.stdout, planStep)
	if !slices.Equal(steps, []string{"Rebuild categories: dev-ruby dev-python"}) {
		t.Fatalf("steps %q", steps)
	}

	// One fetches, and one builds: neither updates the development tools or repairs the merges as an update does.
	commands := planned(got.stdout, planCommand)
	if len(commands) != 2 {
		t.Fatalf("commands %q", commands)
	}

	assertContains(t, commands[1], emergePath(fix)+" -v -1 --keep-going ",
		" -- dev-python/six:0 dev-ruby/fresh:0 dev-ruby/rack:2.2 dev-ruby/rack:3.1 dev-ruby/rake:0 ")
	assertContains(t, got.stderr, "Not rebuilt: dev-ruby/gone:0, which no repository has any more",
		"Not rebuilt: dev-ruby/testing:0, which has no version that can be installed",
		"dev-ruby/fresh-1::gentoo: no metadata cache entry")
}

func TestRebuildRefusesACategoryWithoutPackages(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	rubyTree(t, fix)

	got := fix.run(t, planFlag, colorOff, rebuildFlag, "dev-rubyy dev-ruby dev-perl")
	if got.status == 0 {
		t.Error("status 0; want a failure")
	}

	assertContains(t, got.stderr, "No installed package in dev-rubyy\n", "No installed package in dev-perl\n")
	assertLacks(t, got.stdout, planCommand)
}

func TestRebuildSkipsWhenNothingCanBeInstalled(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	tree := portagetest.New(t)
	tree.Installed("dev-ruby/gone-1", "0", nil)
	fix.sys.root = tree.Dir

	got := fix.run(t, planFlag, colorOff, rebuildFlag, rubyCategory)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "Skipped: No package of dev-ruby can be installed")
	assertLacks(t, got.stdout, planCommand)
}

func TestRebuildProblems(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{rebuildFlag, "dev-ruby dev-python"}, nil},
		{[]string{rebuildFlag, " "}, []string{"--rebuild requires at least one category"}},
		{[]string{rebuildFlag, ""}, []string{"--rebuild requires at least one category"}},
		{[]string{rebuildFlag, "dev-ruby/* -x"}, []string{
			"Invalid category for --rebuild: dev-ruby/*. Expected one such as dev-ruby.",
			"Invalid category for --rebuild: -x. Expected one such as dev-ruby.",
		}},
		{[]string{rebuildFlag, rubyCategory, packagesOnlyFlag, rustBin}, []string{
			"--rebuild cannot be combined with --packages-only, --system, --world or --full",
		}},
		{[]string{rebuildFlag, rubyCategory, "--full"}, []string{
			"--rebuild cannot be combined with --packages-only, --system, --world or --full",
		}},
	} {
		set, err := parsed(t, map[string]string{}, test.args...)
		if err != nil {
			t.Fatal(err)
		}

		if got := set.validate(func(string) bool { return true }); !slices.Equal(got, test.want) {
			t.Errorf("%q: %q; want %q", test.args, got, test.want)
		}
	}
}

func TestRebuildNeedsThePackageDatabase(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	got := fix.run(t, planFlag, colorOff, rebuildFlag, rubyCategory)
	if got.status == 0 {
		t.Error("status 0; want a failure")
	}

	assertContains(t, got.stderr, "Cannot read the installed packages: ")
}
