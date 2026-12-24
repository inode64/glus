package configcheckcmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	rootFlag = "--root"
	keywords = "KEYWORDS"
	iuse     = "IUSE"
	stable   = "amd64"
	unmask   = "/etc/portage/package.unmask"
	// oneLine is the summary of the review of system.
	oneLine = "glus config-check: 1 line to review, of 2 lines\n"
)

// system has a stable and a testing version of a package, the first installed, and a package.accept_keywords line
// that each version needs or does not.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywords: stable})
	tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{keywords: "~amd64"})
	tree.Ebuild(portagetest.Main, "app-misc/bar-1", map[string]string{keywords: stable, iuse: "ssl"})
	tree.Installed("app-misc/foo-1", "0", nil)
	tree.File("/etc/portage/package.accept_keywords", "app-misc/foo\n=app-misc/foo-1\n")

	return tree
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), args, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestConfigCheck(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir)

	want := "/etc/portage/package.accept_keywords:2: =app-misc/foo-1: not needed: each version it matches is " +
		"accepted without it: 1\n"
	if status != cli.ExitFound || stdout != want ||
		stderr != oneLine {
		t.Fatalf("config-check = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	// Without a terminal the findings are written all the same; --no-interactive asks for it on one.
	if again, written, _ := run(t, rootFlag, tree.Dir, "--no-interactive"); again != status || written != stdout {
		t.Fatalf("config-check --no-interactive = %d, stdout %q", again, written)
	}

	tree.File("/etc/portage/package.accept_keywords", "app-misc/foo\n")
	tree.File(unmask, "app-misc/bar\n")

	status, stdout, stderr = run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || !strings.HasPrefix(stdout, unmask+":1: app-misc/bar: not needed: ") ||
		stderr != oneLine {
		t.Fatalf("config-check = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	// bar is not installed: only --uninstalled tells it.
	tree.File(unmask, "")

	status, stdout, _ = run(t, rootFlag, tree.Dir)
	if status != cli.ExitOK || stdout != "" {
		t.Fatalf("config-check of a clean configuration = %d, stdout %q", status, stdout)
	}

	tree.File("/etc/portage/package.use", "app-misc/bar ssl\n")

	status, stdout, _ = run(t, rootFlag, tree.Dir, "--uninstalled")
	if status != cli.ExitFound ||
		stdout != "/etc/portage/package.use:1: app-misc/bar ssl: no installed package matches it\n" {
		t.Fatalf("config-check --uninstalled = %d, stdout %q", status, stdout)
	}
}

func TestConfigCheckAsJSON(t *testing.T) {
	t.Parallel()

	tree := system(t)
	// The metadata of baz cannot be read: its entry is not judged.
	tree.Ebuild(portagetest.Main, "app-misc/baz-1", nil)
	tree.File("/etc/portage/package.use", "app-misc/baz ssl\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "--json")

	var got report

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitIncomplete || err != nil || stderr != "" {
		t.Fatalf("config-check --json = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	if got.Lines != 3 || len(got.Findings) != 1 || len(got.Problems) != 1 ||
		got.Findings[0] != (finding{
			File: "/etc/portage/package.accept_keywords", Kind: "not-needed", Entry: "=app-misc/foo-1",
			Reason: "not needed: each version it matches is accepted without it: 1", Line: 2,
		}) {
		t.Fatalf("config-check --json = %+v", got)
	}

	tree.File("/etc/portage/package.use", "")
	tree.File("/etc/portage/package.accept_keywords", "app-misc/foo\n")

	status, stdout, _ = run(t, rootFlag, tree.Dir, "--json")
	if status != cli.ExitOK || stdout != `{"findings":[],"problems":[],"lines":1}`+"\n" {
		t.Fatalf("config-check --json of a clean configuration = %d, stdout %q", status, stdout)
	}
}

func TestConfigCheckRefusesATreeThatIsNotMounted(t *testing.T) {
	t.Parallel()

	// The repositories are shared over NFS and mounted on demand: below the mount point lies an old copy.
	tree := system(t)
	tree.File("/etc/fstab", "server:/var/db/repos /var/db/repos nfs noauto 0 0\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || stdout != "" ||
		stderr != "glus config-check: /var/db/repos "+fstab.ErrNotMounted.Error()+"\n" {
		t.Fatalf("config-check with the tree not mounted = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestConfigCheckUsage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		message string
		args    []string
	}{
		{args: []string{"extra"}, message: "glus config-check: unexpected argument extra\n\nusage: glus config-check "},
		{args: []string{"--bogus"}, message: "glus config-check: flag provided but not defined: -bogus\n"},
		{args: []string{rootFlag, t.TempDir()}, message: "glus config-check: "},
		{args: []string{rootFlag, "/nonexistent/glus"}, message: "glus config-check: "},
	} {
		status, stdout, stderr := run(t, test.args...)
		if status != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, test.message) {
			t.Errorf("config-check %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr,
				test.message)
		}
	}

	status, stdout, _ := run(t, "--help")
	if status != cli.ExitOK || !strings.HasPrefix(stdout, "usage: glus config-check ") {
		t.Fatalf("config-check --help = %d, stdout %q", status, stdout)
	}
}
