package updatecmd

import (
	"os"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
)

const (
	compilerFlag  = "--rebuild-compiler"
	stableKeyword = "amd64"
)

func nativeTree(t *testing.T, fix *fixture) *portagetest.Tree {
	t.Helper()
	tree := portagetest.New(t)

	data, err := os.ReadFile("../compilerplan/testdata/gcc.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.Installed("app-misc/native-example-1", "0", nil)
	tree.File("/var/db/pkg/app-misc/native-example-1/environment.bz2", string(data))
	tree.Ebuild(portagetest.Main, "app-misc/native-example-1", map[string]string{keywordsVar: stableKeyword})
	tree.Ebuild(portagetest.Main, "app-misc/native-example-2", map[string]string{keywordsVar: stableKeyword})
	fix.sys.root = tree.Dir

	return tree
}

func TestCompilerRebuildForcesSourcesAndInstalledVersion(t *testing.T) {
	t.Parallel()
	fix := newFixture(t, "environment:\n  EMERGE_OPTS: '-uK --depclean'\n")
	nativeTree(t, fix)
	fix.setenv("EMERGE_DEFAULT_OPTS", "--usepkgonly --noreplace")
	got := fix.run(t, planFlag, colorOff, compilerFlag, "gcc")
	assertStatus(t, got, 0)

	commands := planned(got.stdout, planCommand)
	if len(commands) != 2 {
		t.Fatalf("commands: %q", commands)
	}

	for _, command := range commands {
		assertContains(t, command, "--ignore-default-opts", "--usepkg=n", "--getbinpkg=n",
			"-- =app-misc/native-example-1:0::gentoo")
		assertLacks(
			t,
			command,
			"-uK",
			"--depclean",
			"native-example-2",
			"--noreplace",
			"--usepkgonly",
			"--getbinpkgonly",
		)
	}
}

func TestCompilerRebuildPretendRunsOnlyResolver(t *testing.T) {
	t.Parallel()
	fix := newFixture(t, "")
	nativeTree(t, fix)
	got := fix.run(t, pretendFlag, colorOff, compilerFlag, "gcc")
	assertStatus(t, got, 0)

	calls := fix.calls(t, emergeFn)
	if len(calls) != 1 || !strings.Contains(calls[0], " -p ") {
		t.Fatalf("calls %q", calls)
	}
}

func TestCompilerRebuildRefusesBinaryOnlyAndBlockedPlans(t *testing.T) {
	t.Parallel()

	for _, binary := range []bool{false, true} {
		fix := newFixture(t, "")
		tree := nativeTree(t, fix)

		args := []string{planFlag, colorOff, compilerFlag, "gcc"}
		if binary {
			args = append(args, "--binary", "only")
		} else {
			tree.File("/etc/portage/package.mask", "=app-misc/native-example-1\n")
		}

		got := fix.run(t, args...)
		if got.status == 0 {
			t.Fatal("unsafe plan accepted")
		}

		assertLacks(t, got.stdout, planCommand)
	}
}

func TestCompilerRebuildRejectsConflictingModes(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{compilerFlag, "gcc", fullFlag},
		{compilerFlag, "clang", "--deep"},
		{"--include-unknown"},
		{"--rebuild-packages", "app-misc/native-example"},
		{compilerFlag, "not-a-compiler"},
		{compilerFlag, ""},
	} {
		set, err := parsed(t, map[string]string{}, args...)
		if err != nil {
			t.Fatal(err)
		}

		if len(set.validate(func(string) bool { return true })) == 0 {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestCompilerExclusionAliasesPreventInspectionAndCompilation(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"-X", "--exclude", "-e"} {
		fix := newFixture(t, "")
		tree := nativeTree(t, fix)
		tree.File("/var/db/pkg/app-misc/native-example-1/environment.bz2", "broken")

		got := fix.run(t, planFlag, colorOff, compilerFlag, "gcc", "--include-unknown", flag, "app-misc/*")
		assertStatus(t, got, 0)
		assertContains(t, got.stdout, "0 inspected, 0 selected")
		assertLacks(t, got.stdout, planCommand)
		assertLacks(t, got.stderr, "environment", "invalid")
	}
}

func TestCompilerExclusionsReachEmergeAsItTakesThem(t *testing.T) {
	t.Parallel()

	for word, option := range map[string]string{
		"=app-misc/other-1": "--exclude=app-misc/other:0", "@heavy": "--exclude=app-misc/other:0",
		"app-misc/oth*": `--exclude=app-misc/oth\*`,
	} {
		fix := newFixture(t, "")
		tree := nativeTree(t, fix)
		tree.Installed("app-misc/other-1", "0", nil)
		tree.File("/etc/portage/sets/heavy", "app-misc/other\n")

		got := fix.run(t, planFlag, colorOff, compilerFlag, "gcc", "-X", word)
		assertStatus(t, got, 0)

		for _, command := range planned(got.stdout, planCommand) {
			assertContains(t, command, " "+option+" --ignore-default-opts")
		}

		assertContains(t, got.stdout, "1 inspected, 1 selected")
	}
}
