package ebuilddiffcmd

import (
	"bytes"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb"
)

const (
	rootFlag = "--root"
	foo      = "app-misc/foo-1"
	fooFile  = "foo-1.ebuild"
	eapi     = "EAPI=8"
	arch     = "amd64"
	unstable = "~amd64"
)

// merged is the ebuild of foo as Portage merged it.
const merged = `# Copyright 2025
EAPI=8

inherit autotools

DESCRIPTION="old"
KEYWORDS="~amd64 ~x86"
RDEPEND="
	dev-libs/a
	dev-libs/b
"

src_install() {
	default
	elog "old"
}
`

// updated is the ebuild of foo in its repository now: its comments, metadata, dependencies and messages changed,
// it applies a patch, and amd64 is stable.
const updated = `# Copyright 2026
EAPI=8

inherit autotools

DESCRIPTION="new"
KEYWORDS="amd64 ~x86"
RDEPEND="
	dev-libs/a
"
PATCHES=( "${FILESDIR}"/fix.patch )

src_install() {
	default
	elog "new"
}
`

// system has foo, whose ebuild changed; bar, whose ebuild changed only its comments; gone, whose version left the
// repository; and other, from a repository that is not configured.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, foo, nil)
	tree.File(path.Join(portagetest.MainLocation, "app-misc", "foo", fooFile), updated)
	tree.Installed(foo, "0", map[string]string{fooFile: strings.TrimSuffix(merged, "\n")})

	tree.Ebuild(portagetest.Main, "app-misc/bar-2", nil)
	tree.Installed("app-misc/bar-2", "0", map[string]string{"bar-2.ebuild": "# another comment\n" + eapi})
	tree.Installed("app-misc/gone-1", "0", map[string]string{"gone-1.ebuild": eapi})
	tree.Installed("app-misc/other-1", "0", map[string]string{"other-1.ebuild": eapi, "repository": "other"})

	return tree
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), args, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestEbuildDiff(t *testing.T) {
	t.Parallel()

	tree := system(t)
	status, stdout, stderr := run(t, rootFlag, tree.Dir)

	want := "app-misc/foo-1::gentoo: 1 line added; keyword ~amd64 -> amd64\n" +
		"--- /var/db/pkg/app-misc/foo-1/foo-1.ebuild\n" +
		"+++ /var/db/repos/gentoo/app-misc/foo/foo-1.ebuild\n" +
		"@@ -2 +2 @@\n" +
		" EAPI=8\n" +
		" inherit autotools\n" +
		"+PATCHES=( \"${FILESDIR}\"/fix.patch )\n" +
		" src_install() {\n" +
		" \tdefault\n" +
		" }\n"
	notes := "glus ebuild-diff: 1 of 2 ebuilds changed in the repositories since the merge; 2 packages without an " +
		"ebuild of the installed version\n" +
		"glus ebuild-diff: to rebuild them: emerge --oneshot --nodeps --keep-going =app-misc/foo-1::gentoo\n"

	if status != cli.ExitFound || stdout != want || stderr != notes {
		t.Fatalf("ebuild-diff = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, "--no-interactive")
	if status != cli.ExitFound || stdout != want || stderr != notes {
		t.Fatalf("ebuild-diff --no-interactive = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	status, stdout, _ = run(t, rootFlag, tree.Dir, "--list")
	if status != cli.ExitFound || stdout != "app-misc/foo-1::gentoo: 1 line added; keyword ~amd64 -> amd64\n" {
		t.Fatalf("ebuild-diff --list = %d, stdout %q", status, stdout)
	}
}

func TestEbuildDiffOfSomePackages(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "bar")
	if status != cli.ExitOK || stdout != "" ||
		stderr != "glus ebuild-diff: 0 of 1 ebuild changed in the repositories since the merge\n" {
		t.Fatalf("ebuild-diff bar = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	status, _, stderr = run(t, rootFlag, tree.Dir, "bar", "app-misc/nothing")
	if status != cli.ExitUsage || !strings.Contains(stderr, "no installed package matches app-misc/nothing") {
		t.Fatalf("ebuild-diff of a package not installed = %d, stderr %q", status, stderr)
	}
}

func TestEbuildDiffAsJSON(t *testing.T) {
	t.Parallel()

	tree := system(t)
	status, stdout, _ := run(t, rootFlag, tree.Dir, "--json")

	var out report

	err := json.Unmarshal([]byte(stdout), &out)
	if err != nil || status != cli.ExitFound || out.Compared != 2 || out.WithoutEbuild != 2 ||
		len(out.Problems) != 0 || len(out.Changes) != 1 {
		t.Fatalf("ebuild-diff --json = %d, %v, %+v", status, err, out)
	}

	found := out.Changes[0]
	if found.Package != foo || found.Repository != portagetest.Main || found.InstalledKeyword != unstable ||
		found.Keyword != arch || found.Added != 1 || found.Removed != 0 ||
		!slices.Contains(found.Diff, "+PATCHES=( \"${FILESDIR}\"/fix.patch )") {
		t.Fatalf("ebuild-diff --json change = %+v", found)
	}
}

func TestEbuildDiffTellsAnEbuildItCannotRead(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, foo, nil)
	tree.Installed(foo, "0", nil)

	status, stdout, stderr := run(t, rootFlag, tree.Dir)

	installed := path.Join(vdb.DatabaseDir, "app-misc", "foo-1", fooFile)
	if status != cli.ExitIncomplete || stdout != "" || !strings.HasPrefix(stderr, "glus ebuild-diff: "+foo+": ") ||
		!strings.Contains(stderr, installed) {
		t.Fatalf("ebuild-diff without the installed ebuild = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}
