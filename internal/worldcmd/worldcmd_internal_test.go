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

const (
	rootFlag      = "--root"
	fixFlag       = "--fix"
	keepFlag      = "--keep"
	redundantFlag = "--redundant"
)

func TestCheckAndFixExitStatuses(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(config.WorldFile, "app-misc/uninstalled\n")

	for _, fix := range []bool{false, true} {
		var stdout, stderr bytes.Buffer

		args := []string{rootFlag, tree.Dir, "--json"}
		want := cli.ExitFound

		if fix {
			args = append(args, fixFlag)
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
		{args: []string{fixFlag, "--check"}, status: cli.ExitUsage},
		{args: []string{keepFlag, "dev-libs/"}, status: cli.ExitUsage},
		{args: []string{redundantFlag, keepFlag, "("}, status: cli.ExitUsage},
		{args: []string{fixFlag, redundantFlag, rootFlag, t.TempDir()}, status: cli.ExitUsage},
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

	status := Run(t.Context(), []string{rootFlag, tree.Dir, fixFlag}, &stdout, &stderr)
	if status != cli.ExitOK || !strings.Contains(stdout.String(), "removed: invalid: invalid atom") {
		t.Fatalf("repair output: %d, %s, %s", status, stdout.String(), stderr.String())
	}
}

func TestRedundantEntriesAreToldAndKept(t *testing.T) {
	t.Parallel()

	const lib = "dev-libs/lib"

	tree := portagetest.New(t)
	tree.Installed("app-misc/top-1", "0", map[string]string{"RDEPEND": lib})
	tree.Installed(lib+"-1", "0", nil)
	tree.Ebuild(portagetest.Main, "app-misc/top-1", map[string]string{"KEYWORDS": "amd64", "RDEPEND": lib})
	tree.Ebuild(portagetest.Main, lib+"-1", map[string]string{"KEYWORDS": "amd64"})
	tree.File(config.WorldFile, "app-misc/top\n"+lib+"\n")

	for _, test := range []struct {
		conf   string
		want   string
		args   []string
		status int
	}{
		{conf: "", args: nil, want: "", status: cli.ExitOK},
		{
			conf: "", args: []string{redundantFlag}, want: lib + ": redundant: needed by app-misc/top",
			status: cli.ExitFound,
		},
		{
			conf: "", args: []string{redundantFlag, keepFlag, "^dev-libs/"},
			want: lib + ": redundant, kept: --keep or world_keep ^dev-libs/; needed by app-misc/top", status: cli.ExitOK,
		},
		{
			conf: "world_keep:\n  - lib$\n", args: []string{redundantFlag},
			want: "kept: --keep or world_keep lib$", status: cli.ExitOK,
		},
	} {
		tree.File("/etc/portage/glus.yml", test.conf)

		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), append([]string{rootFlag, tree.Dir}, test.args...), &stdout, &stderr)
		if status != test.status || !strings.Contains(stdout.String(), test.want) || stderr.Len() != 0 ||
			test.want == "" && stdout.Len() != 0 {
			t.Errorf("%q: %d, %s, %s", test.args, status, stdout.String(), stderr.String())
		}
	}
}
