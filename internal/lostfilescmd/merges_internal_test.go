package lostfilescmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestExplainNamesAnInterruptedMerge(t *testing.T) {
	t.Parallel()

	const merge = "/var/db/pkg/app-misc/-MERGING-foo-2"

	// foo-1 is installed, and a merge of foo-2 stopped two hours ago.
	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, merge+"/COUNTER", "12\n")

	left := time.Now().Add(-2 * time.Hour)

	err := os.Chtimes(filepath.Join(dir, merge), left, left)
	if err != nil {
		t.Fatal(err)
	}

	rules := filepath.Join(t.TempDir(), "test.conf")

	err = os.WriteFile(rules, []byte(lostfilestest.Rules), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), []string{rootFlag, dir, noDefaultsFlag, "-E", rules, explainFlag, merge}, &stdout,
		&stderr, mountinfo)

	want := "interrupted merge: app-misc/foo-2, left " + left.Format(time.DateTime) +
		", app-misc/foo 1 installed\n"
	if status != cli.ExitFound || !strings.Contains(stdout.String(), want) ||
		!strings.HasSuffix(stdout.String(), "verdict: lost\n") {
		t.Fatalf("--explain %s: %d\n%s%s", merge, status, stdout.String(), stderr.String())
	}
}
