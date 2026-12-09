package worldcmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/world"
)

const rootFlag = "--root"

func TestCheckAndFixExitStatuses(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(config.WorldFile, "app-misc/uninstalled\n")

	for _, fix := range []bool{false, true} {
		var stdout, stderr bytes.Buffer

		args := []string{rootFlag, tree.Dir, "--json"}
		want := cli.ExitFound

		if fix {
			args = append(args, "--fix")
			want = cli.ExitOK
		}

		status := Run(t.Context(), args, &stdout, &stderr)

		var report world.Report

		err := json.Unmarshal(stdout.Bytes(), &report)
		if status != want || err != nil || len(report.Findings) != 1 || report.Findings[0].Removed != fix {
			t.Fatalf("fix %v: status %d, %s, %s, %v", fix, status, stdout.String(), stderr.String(), err)
		}
	}

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir}, &stdout, &stderr)
	if status != cli.ExitOK || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("repaired: %d, %s, %s", status, stdout.String(), stderr.String())
	}
}

func TestUsageAndIncompleteReads(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args   []string
		status int
	}{
		{args: []string{"--help"}, status: cli.ExitOK},
		{args: []string{"--fix", "--check"}, status: cli.ExitUsage},
		{args: []string{"extra"}, status: cli.ExitUsage},
		{args: []string{rootFlag, t.TempDir()}, status: cli.ExitIncomplete},
	} {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), test.args, &stdout, &stderr)
		if status != test.status {
			t.Errorf("%q: %d, %s, %s", test.args, status, stdout.String(), stderr.String())
		}
	}

	tree := portagetest.New(t)
	tree.File(config.WorldFile, "invalid\n")

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, tree.Dir, "--fix"}, &stdout, &stderr)
	if status != cli.ExitOK || !strings.Contains(stdout.String(), "removed: invalid: invalid atom") {
		t.Fatalf("repair output: %d, %s, %s", status, stdout.String(), stderr.String())
	}
}
