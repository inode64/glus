package lostfilescmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const makeGlobals = "/usr/share/portage/config/make.globals"

// portageTree is a fixture tree with Portage installed, and a make.globals that sets what Portage's sets.
func portageTree(t *testing.T) (string, string) {
	t.Helper()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.Install(t, dir, "sys-apps/portage-3.0.83", "0", "dir /usr/lib/portage")
	vdbtest.File(t, dir, makeGlobals, `DISTDIR="/var/cache/distfiles"
PKGDIR="/var/cache/binpkgs"
RPMDIR="/var/cache/rpm"
PORTAGE_TMPDIR="/build"
`)
	vdbtest.File(t, dir, "/usr/share/portage/config/repos.conf",
		"[DEFAULT]\nmain-repo = gentoo\n\n[gentoo]\nlocation = /var/db/repos/gentoo\n")
	vdbtest.File(t, dir, "/var/db/repos/gentoo/profiles/repo_name", "gentoo\n")

	return dir, mountinfo
}

// testRules runs --rules-test on the paths in the tree, with the shipped rules, and returns its output.
func testRules(t *testing.T, dir, mountinfo string, paths ...string) string {
	t.Helper()

	list := filepath.Join(t.TempDir(), "paths")

	err := os.WriteFile(list, []byte(strings.Join(paths, "\n")+"\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), []string{rootFlag, dir, "--rules-test", list}, &stdout, &stderr, mountinfo)
	if status != cli.ExitFound && status != cli.ExitOK {
		t.Fatalf("--rules-test: %d\n%s%s", status, stdout.String(), stderr.String())
	}

	return stdout.String()
}

// movedPortageTree is a portageTree whose make.conf and repos.conf move the directories of Portage below /srv, with
// dev-util/ccache installed.
func movedPortageTree(t *testing.T) (string, string) {
	t.Helper()

	dir, mountinfo := portageTree(t)
	vdbtest.Install(t, dir, "dev-util/ccache-4.13.5", "0", "dir /usr/lib/ccache")
	vdbtest.File(t, dir, "/etc/portage/make.conf", `PORTDIR="/srv/gentoo"
DISTDIR="/srv/distfiles/"
PKGDIR="/srv/binpkgs"
PORT_LOGDIR="/srv/log/portage"
EMERGE_LOG_DIR="/srv/log"
RPMDIR=""
CCACHE_DIR="/srv/ccache"
`)
	vdbtest.File(t, dir, "/etc/portage/repos.conf", "[gentoo]\nlocation = /srv/gentoo\n\n"+
		"[local]\nlocation = /srv/repos/local\n")
	vdbtest.File(t, dir, "/srv/gentoo/profiles/repo_name", "gentoo\n")
	vdbtest.Dir(t, dir, "/srv/repos/local")

	return dir, mountinfo
}

func TestPortageDirectoriesFollowItsConfiguration(t *testing.T) {
	t.Parallel()

	dir, mountinfo := movedPortageTree(t)

	got := testRules(t, dir, mountinfo,
		"/srv/gentoo/metadata/timestamp",
		"/srv/repos/local/",
		"/srv/distfiles/foo.tar.xz",
		"/srv/binpkgs/Packages",
		"/srv/log/portage/elog/summary.log",
		"/srv/log/emerge.log",
		"/srv/log/messages",
		"/build/portage/sys-apps/",
		"/build/other/",
		"/srv/ccache/ccache.conf",
		// The default locations, which this system no longer uses.
		"/var/db/repos/gentoo/",
		"/var/cache/distfiles/old.tar.xz",
		"/var/cache/rpm/",
		"/var/log/emerge.log",
		"/var/log/portage/elog/summary.log",
		"/usr/portage/",
	)

	want := strings.Join([]string{
		"covered  /srv/gentoo/metadata/timestamp  # repository gentoo: /srv/gentoo/ at /srv/gentoo",
		"covered  /srv/repos/local/  # repository local: /srv/repos/local/ at /srv/repos/local",
		"covered  /srv/distfiles/foo.tar.xz  # DISTDIR: /srv/distfiles/ at /srv/distfiles",
		"covered  /srv/binpkgs/Packages  # PKGDIR: /srv/binpkgs/ at /srv/binpkgs",
		"covered  /srv/log/portage/elog/summary.log  # PORTAGE_LOGDIR: /srv/log/portage/ at /srv/log/portage",
		"covered  /srv/log/emerge.log  # EMERGE_LOG_DIR: /srv/log/emerge* at /srv/log/emerge.log",
		"visible  /srv/log/messages",
		"covered  /build/portage/sys-apps/  # PORTAGE_TMPDIR: /build/portage/ at /build/portage",
		"visible  /build/other/",
		"covered  /srv/ccache/ccache.conf  # CCACHE_DIR: /srv/ccache/ at /srv/ccache",
		"visible  /var/db/repos/gentoo/",
		"visible  /var/cache/distfiles/old.tar.xz",
		"visible  /var/cache/rpm/",
		"visible  /var/log/emerge.log",
		"visible  /var/log/portage/elog/summary.log",
		"visible  /usr/portage/",
	}, "\n") + "\n"

	if got != want {
		t.Fatalf("--rules-test:\n%s\nwant\n%s", got, want)
	}
}

func TestNoDefaultRulesLeavesPortageDirectoriesOut(t *testing.T) {
	t.Parallel()

	dir, mountinfo := movedPortageTree(t)

	var stdout, stderr bytes.Buffer

	args := []string{rootFlag, dir, noDefaultsFlag, explainFlag, "/srv/distfiles"}
	if status := run(t.Context(), args, &stdout, &stderr, mountinfo); status != cli.ExitOK ||
		strings.Contains(stdout.String(), "rule:") {
		t.Fatalf("--no-default-rules --explain: %d\n%s%s", status, stdout.String(), stderr.String())
	}
}

// TestPortageDirectoriesHaveItsDefaults checks the directories that Portage uses when make.conf sets nothing, and
// that CCACHE_DIR goes with dev-util/ccache.
func TestPortageDirectoriesHaveItsDefaults(t *testing.T) {
	t.Parallel()

	dir, mountinfo := portageTree(t)

	got := testRules(t, dir, mountinfo,
		"/var/db/repos/gentoo/",
		"/var/db/repos/removed-overlay/",
		"/var/cache/distfiles/foo.tar.xz",
		"/var/log/emerge-fetch.log",
		"/var/log/portage/elog/summary.log",
		"/var/log/portage/app-misc:foo-1:20261201-101010.log",
		"/build/ccache/",
	)

	want := strings.Join([]string{
		"covered  /var/db/repos/gentoo/  # repository gentoo: /var/db/repos/gentoo/ at /var/db/repos/gentoo",
		"visible  /var/db/repos/removed-overlay/",
		"covered  /var/cache/distfiles/foo.tar.xz  # DISTDIR: /var/cache/distfiles/ at /var/cache/distfiles",
		"covered  /var/log/emerge-fetch.log  # EMERGE_LOG_DIR: /var/log/emerge* at /var/log/emerge-fetch.log",
		"covered  /var/log/portage/elog/summary.log  # PORTAGE_LOGDIR: /var/log/portage/elog/ at /var/log/portage/elog",
		"visible  /var/log/portage/app-misc:foo-1:20261201-101010.log",
		"visible  /build/ccache/",
	}, "\n") + "\n"

	if got != want {
		t.Fatalf("--rules-test:\n%s\nwant\n%s", got, want)
	}

	vdbtest.Install(t, dir, "dev-util/ccache-4.13.5", "0", "dir /usr/lib/ccache")

	if got := testRules(t, dir, mountinfo, "/build/ccache/"); got !=
		"covered  /build/ccache/  # CCACHE_DIR: /build/ccache/ at /build/ccache\n" {
		t.Fatalf("--rules-test with dev-util/ccache:\n%s", got)
	}
}

func TestBrokenPortageConfigurationStopsTheScan(t *testing.T) {
	t.Parallel()

	dir, mountinfo := portageTree(t)
	vdbtest.File(t, dir, "/etc/portage/make.conf", "DISTDIR=\"/srv/distfiles\n")

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), []string{rootFlag, dir, "/srv"}, &stdout, &stderr, mountinfo)
	if status != cli.ExitUsage || !strings.Contains(stderr.String(), "portage configuration:") {
		t.Fatalf("scan with a broken make.conf: %d\n%s%s", status, stdout.String(), stderr.String())
	}
}
