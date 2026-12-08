package emergecmd_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

const (
	compilerFlag = "--rebuild-compiler"
	gccFamily    = "gcc"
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

	status, _, _ = run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, "--include-unknown")
	if status != cli.ExitIncomplete {
		t.Fatalf("missing installed version accepted: %d", status)
	}
}

func TestCompilerInventoryRejectsInvalidModes(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--include-unknown"}, {compilerFlag, ""}, {compilerFlag, "rust"}, {compilerFlag, gccFamily, "--deep"},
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
		args := append([]string{rootFlag, tree.Dir, compilerFlag, gccFamily, "--include-unknown"}, exclusion...)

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

	status, stdout, stderr := run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, "--include-unknown",
		"-X", "updated current", "--json")
	if status != cli.ExitOK || stderr != "" || !json.Valid([]byte(stdout)) || strings.Contains(stdout, `"atom"`) {
		t.Fatalf("all excluded: %d, %s %s", status, stdout, stderr)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, compilerFlag, gccFamily, "--include-unknown",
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
