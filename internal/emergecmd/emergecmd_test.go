package emergecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/emergecmd"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	rootFlag    = "--root"
	checkFlag   = "--check"
	keywordsVar = "KEYWORDS"
	stable      = "amd64"
)

// system has an update, a current package with a masked newer version, and a world file.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed("app-misc/updated-1", "0", nil)
	tree.Installed("app-misc/current-1", "0", nil)
	tree.Ebuild(portagetest.Main, "app-misc/updated-2", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/current-1", map[string]string{keywordsVar: stable})
	tree.Ebuild(portagetest.Main, "app-misc/current-2", map[string]string{keywordsVar: "~" + stable})
	tree.File("/var/lib/portage/world", "app-misc/updated\n")

	return tree
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := emergecmd.Run(t.Context(), args, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestRunListsUpdates(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	want := "[U ] app-misc/updated:0 1 -> 2::gentoo @world\nTotal: 1 package (1 upgrade)\n"

	if status != cli.ExitFound || stdout != want || stderr != "" {
		t.Errorf("run = %d\n%s%s\nwant %d\n%s", status, stdout, stderr, cli.ExitFound, want)
	}

	status, stdout, _ = run(t, "-v", "app-misc/current", rootFlag, tree.Dir)
	want = "[= ] app-misc/current:0 1::gentoo\n     masked 2::gentoo: keyword ~amd64\nTotal: 0 packages\n"

	if status != cli.ExitOK || stdout != want {
		t.Errorf("run -v current = %d\n%s\nwant\n%s", status, stdout, want)
	}

	status, stdout, _ = run(t, rootFlag, tree.Dir, "--", "app-misc/missing")
	want = "[! ] app-misc/missing (no ebuild in the repositories)\nTotal: 0 packages, 1 without a visible version\n"

	if status != cli.ExitOK || stdout != want {
		t.Errorf("run missing = %d\n%s\nwant\n%s", status, stdout, want)
	}
}

func TestRunTellsHowLongEachPackageTakesToBuild(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, "-t", rootFlag, tree.Dir)
	want := "[U ] app-misc/updated:0 1 -> 2::gentoo @world\nTotal: 1 package (1 upgrade)\n" +
		"Build time: unknown: read the log: "

	if status != cli.ExitFound || !strings.HasPrefix(stdout, want) || stderr != "" {
		t.Errorf("run -t without a log = %d\n%s%s", status, stdout, stderr)
	}

	tree.File("/var/log/emerge.log", "1700000000:  >>> emerge (1 of 1) app-misc/updated-1 to /\n"+
		"1700000090:  ::: completed emerge (1 of 1) app-misc/updated-1 to /\n")

	status, stdout, stderr = run(t, "--time", "-v", rootFlag, tree.Dir)
	want = "[= ]        app-misc/current:0 1::gentoo\n     masked 2::gentoo: keyword ~amd64\n" +
		"[U ] 1m30s  app-misc/updated:0 1 -> 2::gentoo @world\n" +
		"Total: 1 package (1 upgrade)\nBuild time: about 1m30s\n"

	if status != cli.ExitFound || stdout != want || stderr != "" {
		t.Errorf("run --time = %d\n%s%s\nwant\n%s", status, stdout, stderr, want)
	}

	status, stdout, stderr = run(t, "-t", "--json", rootFlag, tree.Dir)
	if status != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, "glus emerge: -t and --json do not go") {
		t.Errorf("run -t --json = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestRunRefusesATreeThatIsNotMounted(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/fstab", "server:/var/db/repos /var/db/repos nfs noauto 0 0\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || stdout != "" ||
		stderr != "glus emerge: /var/db/repos "+fstab.ErrNotMounted.Error()+"\n" {
		t.Errorf("run with the tree not mounted = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestRunCheckAnswersWithTheExitStatus(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tests := []struct {
		args []string
		want int
	}{
		{args: nil, want: cli.ExitOK},
		{args: []string{"app-misc/updated"}, want: cli.ExitOK},
		{args: []string{"app-misc/current"}, want: 1},
		{args: []string{"app-misc/missing"}, want: 1},
	}

	for _, test := range tests {
		args := append([]string{checkFlag, rootFlag, tree.Dir}, test.args...)

		status, stdout, stderr := run(t, args...)
		if status != test.want || stdout != "" || stderr != "" {
			t.Errorf("run(--check %v) = %d, stdout %q, stderr %q; want %d and no output", test.args, status, stdout,
				stderr, test.want)
		}
	}

	tree.Ebuild(portagetest.Main, "app-misc/updated-3", nil)

	status, stdout, stderr := run(t, checkFlag, rootFlag, tree.Dir)
	if status != cli.ExitIncomplete || stdout != "" || !strings.Contains(stderr, "no metadata") {
		t.Errorf("incomplete --check = %d, stdout %q, stderr %q; want %d with the problem", status, stdout, stderr,
			cli.ExitIncomplete)
	}
}

func TestRunCheckLeavesOutTheWorldLabels(t *testing.T) {
	t.Parallel()

	tree := system(t)
	world := filepath.Join(tree.Dir, "var", "lib", "portage", "world")

	err := os.Chmod(world, 0)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tree.Root().ReadFile("/var/lib/portage/world")
	if err == nil {
		t.Skip("running as root: the world file stays readable")
	}

	status, _, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || stderr == "" {
		t.Errorf("run = %d, stderr %q; want the warning about the world labels", status, stderr)
	}

	status, _, stderr = run(t, checkFlag, rootFlag, tree.Dir)
	if status != cli.ExitOK || stderr != "" {
		t.Errorf("run --check = %d, stderr %q; want success without warnings", status, stderr)
	}
}

func TestRunWritesJSON(t *testing.T) {
	t.Parallel()

	status, stdout, _ := run(t, "--json", rootFlag, system(t).Dir)
	if status != cli.ExitFound {
		t.Fatalf("status %d; want %d", status, cli.ExitFound)
	}

	records := decode(t, stdout)
	if len(records) != 4 {
		t.Fatalf("JSON lines\n%s\nwant header, two packages and summary", stdout)
	}

	if records[0]["type"] != "header" || records[0]["arch"] != "amd64" {
		t.Errorf("header %v", records[0])
	}

	if current := records[1]; current["status"] != "current" || current["masked"] == nil {
		t.Errorf("current package %v; want its masked newer version", current)
	}

	if updated := records[2]; updated["status"] != "U" || updated["best"] != "2" || updated["installed"] != "1" {
		t.Errorf("updated package %v", updated)
	}

	summary, isObject := records[3]["summary"].(map[string]any)
	if !isObject || records[3]["type"] != "summary" || summary["updates"] != 1.0 || summary["current"] != 1.0 {
		t.Errorf("summary %v", records[3])
	}
}

func TestRunReportsIncompleteChecks(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.Ebuild(portagetest.Main, "app-misc/updated-3", nil)

	status, _, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitIncomplete || !strings.Contains(stderr, "app-misc/updated-3::gentoo: no metadata") {
		t.Errorf("run = %d, stderr %q; want an incomplete check", status, stderr)
	}
}

func TestRunWarnsAboutSkippedLines(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/portage/package.mask", "not an atom\n")

	status, _, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || !strings.HasPrefix(stderr, "glus emerge: warning: /etc/portage/package.mask: ") {
		t.Errorf("run = %d, stderr %q; want a warning", status, stderr)
	}
}

func TestRunRejectsUsageAndConfigurationErrors(t *testing.T) {
	t.Parallel()

	tree := system(t)
	broken := portagetest.New(t)

	err := os.Remove(filepath.Join(broken.Dir, "etc", "portage", "make.profile"))
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"--json", "-v"},
		{checkFlag, "--json"},
		{checkFlag, "-v"},
		{checkFlag, "-t"},
		{"--unknown"},
		{rootFlag, tree.Dir, "unknown"},
		{rootFlag, tree.Dir, "@unknown"},
		{rootFlag, broken.Dir},
		{rootFlag, filepath.Join(tree.Dir, "missing")},
	} {
		status, _, stderr := run(t, args...)
		if status != cli.ExitUsage || !strings.HasPrefix(stderr, "glus emerge: ") {
			t.Errorf("run(%v) = %d, stderr %q; want %d", args, status, stderr, cli.ExitUsage)
		}
	}

	if status, stdout, _ := run(t, "-h"); status != cli.ExitOK || !strings.HasPrefix(stdout, "usage: glus emerge") {
		t.Errorf("run(-h) = %d, %q", status, stdout)
	}
}

func TestRunStopsWhenInterrupted(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var stdout, stderr bytes.Buffer

	if status := emergecmd.Run(ctx, []string{rootFlag, system(t).Dir}, &stdout, &stderr); status != cli.ExitIncomplete {
		t.Errorf("interrupted run = %d, stderr %q; want %d", status, stderr.String(), cli.ExitIncomplete)
	}
}

// decode parses JSON Lines.
func decode(t *testing.T, stdout string) []map[string]any {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	records := make([]map[string]any, 0, len(lines))

	for _, line := range lines {
		var record map[string]any

		err := json.Unmarshal([]byte(line), &record)
		if err != nil {
			t.Fatal(err)
		}

		records = append(records, record)
	}

	return records
}
