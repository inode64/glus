package updatecmd

import (
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// namedRemoval is a host with app-misc/old-1, which nothing needs, and app-misc/kept-1, which app-misc/user-2
// needs, as its emerge tells; nothing is in use.
func namedRemoval(t *testing.T) *fixture {
	t.Helper()

	fix := commandFixture(t, cleanCommand, "")
	fix.sys.root = t.TempDir()

	for _, cpv := range []string{"app-misc/old-1", "app-misc/kept-1", "app-misc/user-2"} {
		vdbtest.Install(t, fix.sys.root, cpv, "0")
	}

	vdbtest.File(t, fix.sys.root, "/proc/sys/kernel/osrelease", "6.12\n")
	fix.behave(t, emergeFn, `case "$*" in
*"--verbose --pretend --depclean -- =app-misc/old-1") printf '%s\n' "All selected packages: =app-misc/old-1" ;;
*"--pretend --depclean -- =app-misc/kept-1") printf '%s\n' "  app-misc/kept-1 pulled in by:" \
	"    app-misc/user-2 requires app-misc/kept" "" ">>> No packages selected for removal by depclean" ;;
esac`)

	return fix
}

func TestCleanRemovesTheNamedPackagesThatNothingNeeds(t *testing.T) {
	t.Parallel()

	fix := namedRemoval(t)

	// emerge --depclean drops their entries of world; the usual clean follows.
	assertStatus(t, fix.run(t, colorOff, quietFlag, "app-misc/old"), 0)
	assertContains(t, allCalls(t, fix), "emerge --ask=n --color n --verbose --pretend --depclean -- =app-misc/old-1\n"+
		"emerge --ask=n --color n --depclean =app-misc/old-1\nemerge --ask=n --color n --pretend --depclean\n"+cleanDistfiles)
}

func TestCleanTellsWhatNeedsTheNamedPackages(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, want string
	}{
		{"app-misc/kept", "Nothing is removed: other packages need them:\n" +
			"[ERROR]   app-misc/kept-1: needed by app-misc/user-2 requires app-misc/kept\n"},
		{"=app-misc/old-2", "Nothing is removed: glus clean cannot remove them:\n" +
			"[ERROR]   =app-misc/old-2: no installed package\n"},
	} {
		fix := namedRemoval(t)

		// The run stops: what the named packages pulled in stays as well.
		got := fix.run(t, colorOff, quietFlag, test.name)
		assertStatus(t, got, refused)
		assertContains(t, got.stderr, test.want)
		assertLacks(t, allCalls(t, fix), "--depclean =", cleanDistfiles)
	}
}

func TestCleanTakesPackagesOnlyAsAtoms(t *testing.T) {
	t.Parallel()

	fix := namedRemoval(t)

	got := fix.run(t, colorOff, "old")
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus clean removes installed packages, named as category/name or as an atom: old")
}
