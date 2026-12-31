package emergecmd_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	compilerFlag = "--rebuild-compiler"
	gccFamily    = "gcc"
	deepFlag     = "--deep"
	bdepsFlag    = "--with-bdeps"
	worldSet     = "@world"
	unknownFlag  = "--include-unknown"
)

func TestCompilerInventoryJSONAndCheck(t *testing.T) {
	t.Parallel()
	tree := system(t)

	data, err := os.ReadFile("../compilerplan/testdata/gcc.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/var/db/pkg/app-misc/current-1/environment.bz2", string(data))

	status, stdout, stderr := run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, "--json")
	if status != cli.ExitFound || !json.Valid([]byte(stdout)) || stderr != "" {
		t.Fatalf("inventory %d: %s %s", status, stdout, stderr)
	}

	if !strings.Contains(stdout, `"atom":"=app-misc/current-1:0::gentoo"`) ||
		!strings.Contains(stdout, `"family":"unknown"`) {
		t.Fatal(stdout)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, checkFlag)
	if status != cli.ExitOK || stdout != "" || stderr != "" {
		t.Fatalf("check %d: %s %s", status, stdout, stderr)
	}

	status, _, _ = run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, unknownFlag)
	if status != cli.ExitIncomplete {
		t.Fatalf("missing installed version accepted: %d", status)
	}
}

func TestCompilerInventoryTellsHowLongTheSelectedPackagesTakeToBuild(t *testing.T) {
	t.Parallel()

	tree := system(t)

	data, err := os.ReadFile("../compilerplan/testdata/gcc.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/var/db/pkg/app-misc/current-1/environment.bz2", string(data))
	tree.File("/var/log/emerge.log", "1700000000:  >>> emerge (1 of 1) app-misc/current-1 to /\n"+
		"1700000090:  ::: completed emerge (1 of 1) app-misc/current-1 to /\n")

	status, stdout, stderr := run(t, "-t", rootFlag, tree.Dir, compilerFlag, gccFamily)
	if status != cli.ExitFound || stderr != "" ||
		!strings.HasPrefix(stdout, "[R] 1m30s  =app-misc/current-1:0::gentoo compiler=gcc ") ||
		!strings.Contains(stdout, "\n[-]        =app-misc/updated-1:0::gentoo compiler=unknown ") ||
		!strings.HasSuffix(stdout, " blocked\nBuild time: about 1m30s\n") {
		t.Fatalf("inventory -t = %d\n%s%s", status, stdout, stderr)
	}
}

func TestCompilerInventoryRejectsInvalidModes(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{unknownFlag},
		{compilerFlag, ""},
		{compilerFlag, "not-a-compiler"},
		{compilerFlag, "go,rust", unknownFlag},
		{compilerFlag, gccFamily, bdepsFlag, "n"},
		{compilerFlag, gccFamily, deepFlag, "--ignore-built-slot-operator-deps", "y"},
		{compilerFlag, gccFamily, deepFlag, "--dynamic-deps", "n"},
	} {
		status, _, _ := run(t, args...)
		if status != cli.ExitUsage {
			t.Fatalf("%q: %d", args, status)
		}
	}
}

func TestCompilerExclusionSkipsUnreadablePackagesBeforeInspection(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/var/db/pkg/app-misc/updated-1/environment.bz2", "broken")

	for _, exclusion := range [][]string{
		{"--exclude", "app-misc/updated"},
		{"-X", "=app-misc/updated-1:0::gentoo"},
		{"--exclude=app-misc/up*"},
	} {
		args := append([]string{rootFlag, tree.Dir, compilerFlag, gccFamily, unknownFlag}, exclusion...)

		status, stdout, stderr := run(t, args...)
		if status != cli.ExitFound || stderr != "" || strings.Contains(stdout, "updated") ||
			!strings.Contains(stdout, "1 inspected, 1 selected") {
			t.Fatalf("%q: %d, %s %s", exclusion, status, stdout, stderr)
		}
	}
}

func TestCompilerExclusionSupportsListsAndRejectsInvalidAtoms(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, unknownFlag,
		"-X", "updated current", "--json")
	if status != cli.ExitOK || stderr != "" || stdout != `{"packages":[]}`+"\n" {
		t.Fatalf("all excluded: %d, %s %s", status, stdout, stderr)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, unknownFlag,
		"--exclude", "app-misc/*", checkFlag)
	if status != cli.ExitFound || stdout != "" || stderr != "" {
		t.Fatalf("check all excluded: %d, %s %s", status, stdout, stderr)
	}

	for _, args := range [][]string{
		{compilerFlag, gccFamily, "-X", "cat/pkg:bad:slot"},
		{"--exclude", "app-misc/current"},
	} {
		status, _, _ = run(t, append([]string{rootFlag, tree.Dir}, args...)...)
		if status != cli.ExitUsage {
			t.Fatalf("invalid exclusion %q: %d", args, status)
		}
	}
}

func TestCompilerInventoryFollowsDependenciesWithDeep(t *testing.T) {
	t.Parallel()

	const (
		top, unrelated   = "app-misc/top", "app-misc/unrelated"
		leaf, lib, build = "dev-libs/leaf", "dev-libs/run", "dev-util/build"
	)

	tree := portagetest.New(t)
	tree.Installed(top+"-1", "0", map[string]string{runDependency: lib, "BDEPEND": build})
	tree.Installed(unrelated+"-1", "0", nil)
	tree.Installed(leaf+"-1", "0", nil)
	tree.Installed(lib+"-1", "0", map[string]string{runDependency: leaf})
	tree.Installed(build+"-1", "0", nil)
	tree.File("/var/lib/portage/world", top+"\n")

	for _, test := range []struct {
		args []string
		want []string
	}{
		{args: []string{worldSet}, want: []string{top}},
		{args: []string{"-D", worldSet}, want: []string{top, leaf, lib, build}},
		{args: []string{deepFlag, bdepsFlag, "n", worldSet}, want: []string{top, leaf, lib}},
		{args: []string{"-D"}, want: []string{top, unrelated, leaf, lib, build}},
	} {
		status, stdout, stderr := run(t, append([]string{rootFlag, tree.Dir, compilerFlag, gccFamily}, test.args...)...)

		lines := make([]string, 0, len(test.want)+1)
		for _, name := range test.want {
			lines = append(lines, "[-] ="+name+
				"-1:0::gentoo compiler=unknown native-files=0 (incomplete compiler evidence)")
		}

		want := strings.Join(append(lines, fmt.Sprintf("Total: %d inspected, 0 selected, %d indeterminate, 0 blocked\n",
			len(test.want), len(test.want))), "\n")

		if status != cli.ExitOK || stdout != want || stderr != "" {
			t.Errorf("%q: %d\n%s%s\nwant\n%s", test.args, status, stdout, stderr, want)
		}
	}
}

func TestRebuildCompilerCheckOmitsWorldLabelWarning(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/tool-1", map[string]string{keywordsVar: stable})
	tree.Installed("app-misc/tool-1", "0", nil)
	vdbtest.Link(t, tree.Dir, "/var/lib/portage/world", "/var/lib/portage/world")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, "--check", "app-misc/tool")
	if status != 1 || stdout != "" || strings.Contains(stderr, "no world labels") {
		t.Fatalf("--rebuild-compiler --check = %d, stdout %q, stderr %q; want status 1 without world label warning",
			status, stdout, stderr)
	}
}
