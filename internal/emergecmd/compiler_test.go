package emergecmd_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

const compilerFlag = "--rebuild-compiler"

func TestCompilerInventoryJSONAndCheck(t *testing.T) {
	t.Parallel()
	tree := system(t)

	data, err := os.ReadFile("../compilerplan/testdata/gcc.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/var/db/pkg/app-misc/current-1/environment.bz2", string(data))

	status, stdout, stderr := run(t, rootFlag, tree.Dir, compilerFlag, "gcc", "--json")
	if status != cli.ExitFound || !json.Valid([]byte(stdout)) || stderr != "" {
		t.Fatalf("inventory %d: %s %s", status, stdout, stderr)
	}

	if !strings.Contains(stdout, `"atom":"=app-misc/current-1:0::gentoo"`) ||
		!strings.Contains(stdout, `"family":"unknown"`) {
		t.Fatal(stdout)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, compilerFlag, "gcc", checkFlag)
	if status != cli.ExitOK || stdout != "" || stderr != "" {
		t.Fatalf("check %d: %s %s", status, stdout, stderr)
	}

	status, _, _ = run(t, rootFlag, tree.Dir, compilerFlag, "gcc", "--include-unknown")
	if status != cli.ExitIncomplete {
		t.Fatalf("missing installed version accepted: %d", status)
	}
}

func TestCompilerInventoryRejectsInvalidModes(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--include-unknown"}, {compilerFlag, ""}, {compilerFlag, "rust"}, {compilerFlag, "gcc", "--deep"},
	} {
		status, _, _ := run(t, args...)
		if status != cli.ExitUsage {
			t.Fatalf("%q: %d", args, status)
		}
	}
}
