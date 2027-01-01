package updatecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	healthyKernel = "6.12.9-gentoo"
	keywordsVar   = "KEYWORDS"
	makeProfile   = "/etc/portage/make.profile"

	successfulUpdate = "GLUS on host: success (exit 0)\n"
	failedUpdate     = "GLUS on host: failed (exit 1)\nDuration: 3600s\n"
)

// doctorFixture is a healthy system: a profile, a repository synced two hours ago, a package with its ebuild,
// its kernel the newest one, and room for the builds. glus doctor reads FEATURES, PKGDIR, DISTDIR,
// PORTAGE_TMPDIR and EMERGE_DEFAULT_OPTS from its environment, one line each.
func doctorFixture(t *testing.T, conf string) (*fixture, *portagetest.Tree) {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(passwdFile, "portage:x:250:250::/var/lib/portage:/bin/false\n")
	tree.File(groupFile, "portage:x:250:\n")
	tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\n")
	tree.Ebuild(portagetest.Main, "app-misc/kept-1", keywordsStable)
	tree.Installed("app-misc/kept-1", "0", nil)
	tree.File(filepath.Join(portagetest.MainLocation, "metadata", "timestamp.chk"),
		time.Now().Add(-2*time.Hour).Format(time.RFC1123Z)+"\n")
	tree.File("/proc/sys/kernel/osrelease", healthyKernel+"\n")
	tree.File("/boot/vmlinuz-"+healthyKernel, "")

	fix := newFixture(t, conf)
	fix.sys.root = tree.Dir
	fix.shares(t)
	fix.sys.owner = func(fs.FileInfo) (uint32, uint32) { return 250, 250 }
	fix.portageSettings(t, "sandbox userpriv\n\n\n\n\n")

	return fix, tree
}

// keywordsStable are the metadata of an ebuild that the profile of portagetest accepts.
var keywordsStable = map[string]string{keywordsVar: "amd64"} //nolint:gochecknoglobals // Read only.

func (f *fixture) portageSettings(t *testing.T, text string) {
	t.Helper()

	lines := strings.Split(text, "\n")
	for index, name := range []string{featuresVar, pkgdirVar, distdirVar, tmpdirVar, emergeOptsVar} {
		f.setenv(name, lines[index])
	}
}

func (f *fixture) doctor(t *testing.T, args ...string) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := runDoctor(context.Background(), args, f.env, &stdout, &stderr, f.sys)

	return outcome{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

func TestDoctorFindsNothingOnAHealthySystem(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "GLUS doctor on ", ": nothing needs attention\n",
		"\n  ok         profile: "+portagetest.Profile+"\n",
		"\n  ok         tree: gentoo synced ", ", 2 hours ago\n",
		"\n  skipped    update: no run of glus update in "+filepath.Join(fix.dir, "logs")+"\n",
		"\n  skipped    hooks: no update hooks configured\n",
		"\n  ok         news: none unread\n",
		"\n  ok         etc-update: no configuration updates pending\n",
		"\n  ok         preserved-libs: none\n",
		"\n  ok         merges: none interrupted\n",
		"\n  ok         ebuild-permissions: portage can read 1 ebuild\n",
		"\n  ok         no-ebuild: every installed package has its ebuild\n",
		"\n  ok         masked: no installed package is masked by a package.mask\n",
		"\n  skipped    eapi: the layout.conf of gentoo bans and deprecates no EAPI\n",
		"\n  ok         old-slots: one slot each of gcc, Python and LLVM\n",
		"\n  skipped    binpkgs: no binary packages made or used: no buildpkg in FEATURES, no clients, and binary is "+
			"false\n",
		"\n  ok         restart: no process runs replaced files\n",
		"\n  skipped    static-libc: no sys-libs/glibc installed\n",
		"\n  ok         built-with: no program tells that it was built with another version of a library\n",
		"\n  skipped    postgresql: no server has its socket in /run/postgresql\n",
		"\n  ok         kernel: "+healthyKernel+" runs, the newest installed\n",
		"\n  ok         modules: no package builds kernel modules\n",
		"\n  ok         boot: 1.0T free\n",
		"\n  ok         free-space: "+filepath.Join(fix.sys.root, "var")+" (PORTAGE_TMPDIR): 1024.0 GiB, ")
}

func TestDoctorReportsBrokenUpdateHooksWithoutRunningThem(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "hooks:\n  before_compile: prepare-build "+secret+"\n"+
		"  after_compile: finish-build\n  client_prepare: remote-only\n")
	fix.fake(t, "finish-build")

	got := fix.doctor(t, "--json")
	assertStatus(t, got, cli.ExitFound)
	assertLacks(t, got.stdout+got.stderr, secret)

	var report doctorReport

	err := json.Unmarshal([]byte(got.stdout), &report)
	if err != nil {
		t.Fatal(err)
	}

	want := found(hooksKey, stateAttention, "glus update rejects 1 hook", "glus update --plan",
		[]string{"before_compile"})

	if report.Attention != 1 || !slices.ContainsFunc(report.Checks, func(check finding) bool {
		return check.Name == want.Name && check.State == want.State && check.Summary == want.Summary &&
			check.Hint == want.Hint && slices.Equal(check.Items, want.Items)
	}) {
		t.Errorf("report %+v", report)
	}

	fix.fake(t, "prepare-build")
	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "\n  ok         hooks: update hooks passed validation\n")

	if calls := fix.calls(t, "prepare-build", "finish-build"); len(calls) != 0 {
		t.Errorf("ran hooks: %v", calls)
	}
}

func TestDoctorAndUpdateRejectADirectoryAsAHook(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	fix.setenv(beforeCompile, fix.dir)

	got := fix.run(t, planFlag)
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "Invalid GLUS_BEFORE_COMPILE: command not found: "+fix.dir)

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(
		t,
		got.stdout,
		"hooks: glus update rejects 1 hook; glus update --plan\n               before_compile\n",
	)
}

func TestDebianDoctorChecksOnlyApplicableHooks(t *testing.T) {
	t.Parallel()

	fix := debianDoctorFixture(t)
	fix.write(t, "etc/glus/"+confFile, "hooks:\n  before_sync: missing-sync\n  before_clients: missing-client\n")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\n  attention  hooks: glus update rejects 1 hook; glus update --plan\n"+
		"               before_sync\n")
	assertLacks(t, got.stdout, "before_clients")
}

func TestDoctorChecksEbuildsAsTheBuildUser(t *testing.T) {
	t.Parallel()

	const overlay = "/srv/overlay"

	fix, tree := doctorFixture(t, "")
	tree.Repo("extra", overlay, portagetest.Main)
	tree.File(groupFile, "portage:x:250:\nshared:x:500:portage\n")
	tree.Ebuild(portagetest.Main, "app-misc/unreadable-2", nil)
	tree.Ebuild("extra", "app-misc/unreadable-1", nil)
	tree.Ebuild("extra", "app-misc/locked-1", nil)
	tree.File(overlay+"/app-misc/kept/files/other-1.ebuild", "")
	tree.File(overlay+"/metadata/example/example-1.ebuild", "")

	for name, mode := range map[string]fs.FileMode{
		"shared": 0o640, "public": 0o644, "writable": 0o664, "group": 0o604,
	} {
		tree.Ebuild("extra", "app-misc/"+name+"-1", nil)

		err := os.Chmod(filepath.Join(tree.Dir, overlay, "app-misc", name, name+"-1.ebuild"), mode)
		if err != nil {
			t.Fatal(err)
		}
	}

	fix.sys.owner = func(info fs.FileInfo) (uint32, uint32) {
		switch info.Name() {
		case "shared-1.ebuild":
			return 0, 500
		case "group-1.ebuild":
			return 0, 250
		case "kept-1.ebuild":
			return 250, 0
		}

		if info.IsDir() && info.Name() != "locked" {
			return 250, 250
		}

		return 0, 0
	}

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"attention  ebuild-permissions: 4 inaccessible paths",
		portagetest.MainLocation+"/app-misc/unreadable/unreadable-2.ebuild (mode 0600): portage cannot read",
		overlay+"/app-misc/unreadable/unreadable-1.ebuild (mode 0600): portage cannot read",
		overlay+"/app-misc/locked (mode 0700): portage cannot enter",
		overlay+"/app-misc/group/group-1.ebuild (mode 0604): portage cannot read")
	assertLacks(t, got.stdout, "public-1.ebuild", "shared-1.ebuild", "writable-1.ebuild", "kept-1.ebuild",
		"other-1.ebuild", "example-1.ebuild")
}

func TestDoctorChecksEbuildsForTheBuildsWithoutPrivileges(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	fix.sys.owner = func(info fs.FileInfo) (uint32, uint32) {
		if info.Name() == "closed" {
			return 0, 0
		}

		return 250, 250
	}

	for _, name := range []string{"one", "two"} {
		tree.Repo(name, "/srv/closed/"+name, portagetest.Main)
		tree.Ebuild(name, "app-misc/kept-1", nil)
	}

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "attention  ebuild-permissions: 1 inaccessible path;")

	if count := strings.Count(got.stdout, "/srv/closed (mode 0700): portage cannot enter"); count != 1 {
		t.Errorf("the closed directory shows %d times in:\n%s", count, got.stdout)
	}

	// Without userpriv, root builds, who reads every ebuild.
	fix.portageSettings(t, "sandbox\n\n\n\n\n")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "skipped    ebuild-permissions: root builds: no userpriv in FEATURES")
}

func TestDoctorChecksTheTargetOfAnEbuildInALegacyOverlay(t *testing.T) {
	t.Parallel()

	const link = "/srv/extra/app-misc/linked/linked-1.ebuild"

	fix, tree := doctorFixture(t, "")
	tree.File("/etc/portage/make.conf", "PORTDIR_OVERLAY=/srv/extra\nPORTAGE_USERNAME=builder\n")
	tree.File(passwdFile, "builder:x:250:250::/srv:/bin/false\n")
	tree.File("/srv/extra/profiles/repo_name", "extra\n")
	tree.File("/srv/private/source", "")
	vdbtest.Link(t, tree.Dir, link, "/srv/private/source")

	fix.sys.owner = func(info fs.FileInfo) (uint32, uint32) {
		if info.Name() == "private" {
			return 0, 0
		}

		return 250, 250
	}

	got := fix.doctor(t, "--json")
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, `"name":"ebuild-permissions","state":"attention"`,
		"/srv/private (mode 0700): builder cannot enter")
}

func TestDoctorSkipsOnlyTheUnmountedOverlay(t *testing.T) {
	t.Parallel()

	const overlay = "/var/db/repos/extra"

	fix, tree := doctorFixture(t, "")
	tree.Repo("extra", overlay, portagetest.Main)
	tree.Ebuild("extra", "app-misc/hidden-1", nil)
	fix.shares(t, overlay)

	got := fix.doctor(t, "--json")
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, `"name":"ebuild-permissions","state":"ok",`+
		`"summary":"portage can read 1 ebuild; skipped unmounted `+overlay+`"`)
}

func TestDoctorReportsIncompleteEbuildChecks(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File("/etc/portage/repos.conf/other.conf", "[other]\nlocation = /missing\n")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "unknown    ebuild-permissions: portage can read 1 ebuild; incomplete scan",
		"/missing")

	tree.File(passwdFile, "")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "unknown    ebuild-permissions: missing build account: portage")
}

func TestDoctorUsesTheConfiguredPortageEnvironment(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "environment:\n  FEATURES: buildpkg\n  PKGDIR: ${FAKES}/packages\n"+
		"slack_webhook: "+webhook+"\nhealthchecks:\n  update: "+pingURL+"\n")
	fix.setenv("FEATURES", "sandbox")
	fix.setenv("PKGDIR", filepath.Join(fix.dir, "other-packages"))
	fix.setenv("GLUS_HEALTHCHECKS_SYNC", pingURL)
	fix.write(t, "packages/app-misc/kept-1.gpkg.tar", "")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "\n  ok         binpkgs: every installed package has its binary package in "+
		filepath.Join(fix.dir, "packages")+"\n")
	assertLacks(t, got.stdout+got.stderr, secret)
}

// maskInstalled has the repository mask other-2, the only version, and the newer of two versions of leaving.
func maskInstalled(root *portagetest.Tree) {
	root.Ebuild(portagetest.Main, "app-misc/leaving-1", keywordsStable)
	root.Ebuild(portagetest.Main, "app-misc/leaving-2", keywordsStable)
	root.Installed("app-misc/leaving-2", "0", nil)
	root.File(filepath.Join(portagetest.MainLocation, "profiles", "package.mask"),
		"# Removal on 2027-01-01.\napp-misc/other\n>=app-misc/leaving-2\n")
}

// sick breaks every check of the system of fix.
func sick(t *testing.T, fix *fixture, root *portagetest.Tree) {
	t.Helper()

	root.File(filepath.Join(portagetest.MainLocation, "profiles", portagetest.Profile, "deprecated"),
		"default/linux/amd64/23.0\n\nPlease migrate.\n")
	root.File(filepath.Join(portagetest.MainLocation, "metadata", "timestamp.chk"),
		time.Now().Add(-10*24*time.Hour).Format(time.RFC1123Z)+"\n")
	root.File(filepath.Join(newsDir, "news-gentoo.unread"), "2026-01-01-something\n")
	root.File("/etc/portage/make.conf", "CONFIG_PROTECT=\"/etc\"\n")
	root.File("/etc/foo.conf", "old\n")
	root.File("/etc/._cfg0000_foo.conf", "new\n")
	root.File(preservedLibs, `{"dev-libs/old:0": ["dev-libs/old-1", "12", ["/usr/lib64/libold.so.1"]]}`)
	root.File("/usr/lib64/libold.so.1", "")
	root.Installed("app-misc/gone-1", "0", nil)
	root.Ebuild(portagetest.Main, "app-misc/other-2", keywordsStable)
	root.Installed("app-misc/other-2", "0", nil)
	root.Ebuild(portagetest.Main, "virtual/libc-1", keywordsStable)
	root.Installed("virtual/libc-1", "0", nil)
	maskInstalled(root)
	root.File("/proc/120/stat", "120 (nginx) S 1 120 120 0\n")
	root.File("/proc/120/cgroup", "0::/openrc.nginx\n")
	root.File(
		"/proc/120/maps",
		"7f2a1c000000-7f2a1c021000 r-xp 00000000 08:01 1234   /usr/lib64/libssl.so.3 (deleted)\n",
	)
	root.File("/boot/vmlinuz-6.12.10-gentoo", "")

	// A merge of kept-2 stopped two hours ago, and nothing merges now.
	root.File("/proc/1/comm", "init\n")
	root.File("/var/db/pkg/app-misc/-MERGING-kept-2/COUNTER", "12\n")

	left := time.Now().Add(-2 * time.Hour)

	err := os.Chtimes(filepath.Join(root.Dir, "var", "db", "pkg", "app-misc", "-MERGING-kept-2"), left, left)
	if err != nil {
		t.Fatal(err)
	}

	// The last update failed.
	run := filepath.Join("logs", "run-20261201T030000Z-42")
	fix.write(t, filepath.Join(run, marker), "")
	fix.write(t, filepath.Join(run, summary), "GLUS on host: failed (exit 1)\nDuration: 10s\n")

	// The binary packages of kept-1 and leaving-2, and of other-2 with its build; virtual/* makes none.
	fix.write(t, "packages/app-misc/kept-1.gpkg.tar", "")
	fix.write(t, "packages/app-misc/leaving-2.gpkg.tar", "")
	fix.write(t, "packages/app-misc/other/other-2-1.gpkg.tar", "")
	fix.write(t, "packages/Packages", "")
	fix.portageSettings(t, "sandbox userpriv buildpkg\n"+filepath.Join(fix.dir, "packages")+"\n"+
		filepath.Join(
			fix.dir,
			"distfiles",
		)+"\n\n--jobs=2 --buildpkg-exclude 'virtual/* sys-kernel/*-sources' --quiet\n")
	fix.write(t, "distfiles/.keep", "")

	fix.sys.freeSpace = func(path string) (float64, error) {
		if path == filepath.Join(fix.dir, "distfiles") {
			return gib, nil
		}

		return 100 * gib, nil
	}
}

func TestDoctorTellsWhatNeedsAttention(t *testing.T) {
	t.Parallel()

	fix, root := doctorFixture(t, "")
	sick(t, fix, root)

	maskFile := filepath.Join(portagetest.MainLocation, "profiles", "package.mask")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, ": 13 checks need attention\n",
		"\n  attention  profile: "+portagetest.Profile+" is deprecated; eselect profile set default/linux/amd64/23.0\n",
		"\n  attention  tree: gentoo synced ", ", 10 days ago; glus sync\n",
		"\n  attention  update: the last one, started ", ", ended failed (exit 1); glus logs update\n",
		"\n  attention  news: 1 unread; eselect news read\n",
		"\n  attention  etc-update: 1 file with updates pending; glus etc-update\n               /etc/foo.conf\n",
		"\n  attention  preserved-libs: 1 file kept; emerge @preserved-rebuild\n"+
			"               /usr/lib64/libold.so.1 (dev-libs/old-1)\n",
		"\n  attention  merges: 1 merge interrupted; emerge again those wanted, and remove the others with "+
			"glus lostfiles --interactive /var/db/pkg\n               app-misc/kept-2, left ", "; 1 installed\n",
		"\n  attention  no-ebuild: 1 package without ebuild, which nothing updates; replace or remove them\n"+
			"               app-misc/gone-1\n",
		"\n  attention  masked: 2 installed packages masked by a package.mask; glus emerge -v tells why; replace or "+
			"remove those that no version replaces\n"+
			"               =app-misc/leaving-2 (>=app-misc/leaving-2::gentoo in "+maskFile+"): emerge installs "+
			"app-misc/leaving-1\n"+
			"               =app-misc/other-2 (app-misc/other::gentoo in "+maskFile+"): no version replaces it\n",
		"\n  attention  binpkgs: 1 package without binary package in "+filepath.Join(fix.dir, "packages")+
			"; emerge --oneshot --buildpkg with them\n               =app-misc/gone-1\n",
		"\n  attention  restart: 1 service runs replaced files; restart them\n               nginx\n",
		"\n  attention  kernel: Reboot pending: the kernel "+healthyKernel+" runs, and 6.12.10-gentoo is installed; "+
			"reboot\n",
		"\n  attention  free-space: below min_free_gb, 2 GiB; free some space\n               "+
			filepath.Join(fix.dir, "distfiles")+" (DISTDIR): 1.0 GiB\n")

	// --json gives the same, as one object.
	got = fix.doctor(t, "--json")
	assertStatus(t, got, cli.ExitFound)

	var report doctorReport

	err := json.Unmarshal([]byte(got.stdout), &report)
	if err != nil {
		t.Fatalf("%v: %s", err, got.stdout)
	}

	names := make([]string, 0, len(report.Checks))
	for _, check := range report.Checks {
		names = append(names, check.Name)
	}

	want := []string{
		"profile", "tree", "update", hooksKey, "news", "etc-update", "preserved-libs", "merges", "ebuild-permissions",
		"no-ebuild", "masked", "eapi", "old-slots", "binpkgs", "restart", "static-libc", "built-with", "postgresql",
		"kernel", "modules", "boot", "free-space",
	}
	if report.Attention != 13 || report.Host == "" || !slices.Equal(names, want) ||
		!slices.Equal(report.Checks[13].Items, []string{"=app-misc/gone-1"}) {
		t.Errorf("report %+v", report)
	}
}

func TestDoctorSaysWhatItCouldNotCheck(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "clients: [client.example.org]\n")

	err := os.Remove(filepath.Join(fix.sys.root, makeProfile))
	if err != nil {
		t.Fatal(err)
	}

	// Without the configuration of Portage, the installed packages cannot be compared.
	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, ": nothing needs attention\n", "\n  unknown    profile: invalid profile: ",
		makeProfile, "\n  unknown    etc-update: ", "\n  unknown    no-ebuild: ", "\n  unknown    masked: ",
		"\n  unknown    binpkgs: ")
}

func TestDoctorTellsALastUpdateThatIsTooOld(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "min_free_gb: 0\n")

	for name, content := range map[string]string{
		"run-20260101T030000Z-1":  successfulUpdate,
		"run-20260102T030000Z-2":  successfulUpdate,
		"sync-20261205T030000Z-3": "GLUS sync on host: failed (exit 1)\n",
	} {
		fix.write(t, filepath.Join("logs", name, marker), "")
		fix.write(t, filepath.Join("logs", name, summary), content)
	}

	got := fix.doctor(t, "--log-dir", filepath.Join(fix.dir, "logs"))
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\n  attention  update: the last one started 2026-01-02 ", " days ago; glus update\n",
		"\n  skipped    free-space: min_free_gb is 0\n")
}

// emergeUpdateTest is a run of glus update, if any, and an update of world with emerge, which ended well.
type emergeUpdateTest struct {
	// run is when glus update began, result its summary, none if it was cut short, and emerge when emerge began.
	run    time.Time
	emerge time.Time
	result string
	want   []string
	status int
}

func (test emergeUpdateTest) check(t *testing.T) {
	t.Helper()

	fix, tree := doctorFixture(t, "min_free_gb: 0\n")
	tree.File("/var/log/emerge.log", fmt.Sprintf(
		"%d:  *** emerge --update --deep world\n%d:  *** exiting successfully.\n",
		test.emerge.Unix(), test.emerge.Unix()+60,
	))

	if !test.run.IsZero() {
		run := filepath.Join("logs", "run-"+test.run.UTC().Format("20060102T150405Z")+"-1")
		fix.write(t, filepath.Join(run, marker), "")

		if test.result != "" {
			fix.write(t, filepath.Join(run, summary), test.result)
		}

		// A command that ended an hour after the run began.
		meta := filepath.Join(run, "command-1.log"+metaSuffix)
		fix.write(t, meta, "Exit: 0\n")

		ended := test.run.Add(time.Hour)

		err := os.Chtimes(filepath.Join(fix.dir, meta), ended, ended)
		if err != nil {
			t.Fatal(err)
		}
	}

	got := fix.doctor(t, "--log-dir", filepath.Join(fix.dir, "logs"))
	assertStatus(t, got, test.status)
	assertContains(t, got.stdout, test.want...)
}

func daysAgo(days int) time.Time {
	return time.Now().Add(-time.Duration(days) * 24 * time.Hour)
}

func TestDoctorTellsAnUpdateWithEmerge(t *testing.T) {
	t.Parallel()

	recent := []string{"\n  ok         update: the last one succeeded, with emerge, started ", ", 2 days ago\n"}
	old := "\n  attention  update: the last one, with emerge, started "

	for name, test := range map[string]emergeUpdateTest{
		"after a glus update that failed": {
			run: daysAgo(20), result: failedUpdate, emerge: daysAgo(2), status: cli.ExitOK, want: recent,
		},
		"after a glus update that was cut short": {
			run: daysAgo(20), result: "", emerge: daysAgo(2), status: cli.ExitOK, want: recent,
		},
		"without a glus update": {
			run: time.Time{}, result: "", emerge: daysAgo(2), status: cli.ExitOK, want: recent,
		},
		"too old, without a glus update": {
			run: time.Time{}, result: "", emerge: daysAgo(40), status: cli.ExitFound,
			want: []string{old, ", 40 days ago\n"},
		},
		"too old, after a glus update": {
			run: daysAgo(60), result: successfulUpdate, emerge: daysAgo(40), status: cli.ExitFound,
			want: []string{old, ", 40 days ago; glus update\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			test.check(t)
		})
	}
}

// The emerge of a glus update that fails later, as in the check of the libraries, does not make it succeed.
func TestDoctorTellsAFailedUpdateDespiteItsEmerge(t *testing.T) {
	t.Parallel()

	const last = "\n  attention  update: the last one, started "

	failed := []string{last, ", ended failed (exit 1); glus logs update\n"}

	for name, test := range map[string]emergeUpdateTest{
		"within it": {
			run: daysAgo(2), result: failedUpdate, emerge: daysAgo(2).Add(time.Minute), status: cli.ExitFound,
			want: failed,
		},
		"before it": {
			run: daysAgo(2), result: failedUpdate, emerge: daysAgo(3), status: cli.ExitFound, want: failed,
		},
		"within one that was cut short": {
			run: daysAgo(2), result: "", emerge: daysAgo(2).Add(time.Minute), status: cli.ExitFound,
			want: []string{last, ", ended unfinished (exit -); glus logs update\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			test.check(t)
		})
	}
}

func TestDoctorLeavesATreeThatIsNotMountedAlone(t *testing.T) {
	t.Parallel()

	// A client of a tree shared over NFS, which fstab lists with noauto and glus update mounts while it runs.
	fix, tree := doctorFixture(t, "")
	tree.File(filepath.Join(portagetest.MainLocation, "metadata", "timestamp.chk"),
		time.Now().Add(-10*24*time.Hour).Format(time.RFC1123Z)+"\n")
	fix.portageSettings(t, "sandbox userpriv\n\n"+portagetest.MainLocation+"/distfiles\n\n\n")
	fix.shares(t, portagetest.MainLocation)

	// Below the mount point is no tree, or an old one.
	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitOK)

	for _, name := range []string{"profile", "tree", "etc-update", "ebuild-permissions", "no-ebuild", "masked"} {
		assertContains(t, got.stdout,
			"\n  skipped    "+name+": "+portagetest.MainLocation+" is not mounted; glus update mounts it\n")
	}

	assertContains(t, got.stdout, " GiB, "+portagetest.MainLocation+"/distfiles (DISTDIR): not mounted\n")

	// Mounted, the tree is the one of the host that shares it, which syncs it.
	fix.write(t, "mountinfo", rootTable+"40 1 0:42 / "+portagetest.MainLocation+" rw - nfs share rw\n")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\n  ok         profile: "+portagetest.Profile+"\n",
		"\n  attention  tree: gentoo synced ", ", 10 days ago; the host that shares it syncs it\n")
	assertLacks(t, got.stdout, "not mounted")
}

func TestDoctorTakesAMountPointThatFstabWritesWithATrailingSlash(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	fix.shares(t, portagetest.MainLocation+"/")

	got := fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  skipped    profile: "+portagetest.MainLocation+" is not mounted; glus update mounts it\n")
}

func TestDoctorTellsThePackagesWithoutTheModulesOfTheNewestKernel(t *testing.T) {
	t.Parallel()

	// The driver built its modules for an older kernel, and the running one is the newest.
	fix, tree := doctorFixture(t, "")
	tree.Installed("sys-kernel/driver-1", "0", map[string]string{"INHERITED": "linux-info linux-mod-r1"})
	tree.File("/var/db/pkg/sys-kernel/driver-1/CONTENTS",
		"obj /lib/modules/6.12.8-gentoo/extra/driver.ko 0123456789abcdef0123456789abcdef 1\n")
	tree.File("/lib/modules/6.12.8-gentoo/extra/driver.ko", "")
	tree.File("/lib/modules/"+healthyKernel+"/extra/driver.ko", "")

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  modules: 1 package without the modules of "+healthyKernel+
		"; emerge @module-rebuild\n               =sys-kernel/driver-1 (6.12.8-gentoo)\n")

	// Built for the running kernel, the driver lacks the modules of a newer one, which boots next.
	tree.File("/var/db/pkg/sys-kernel/driver-1/CONTENTS",
		"obj /lib/modules/"+healthyKernel+"/extra/driver.ko 0123456789abcdef0123456789abcdef 1\n")

	got = fix.doctor(t)
	assertContains(t, got.stdout, "\n  ok         modules: 1 package builds kernel modules for "+healthyKernel+"\n")

	tree.File("/boot/vmlinuz-6.12.10-gentoo", "")

	got = fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  modules: 1 package without the modules of 6.12.10-gentoo; "+
		"emerge @module-rebuild before the reboot\n               =sys-kernel/driver-1 ("+healthyKernel+")\n")
}

func TestDoctorTellsTheBinaryPackagesThatAClientLacks(t *testing.T) {
	t.Parallel()

	// A client installs the binary packages of another host, and builds local itself.
	fix, tree := doctorFixture(t, "binary: only\n")
	packages := filepath.Join(fix.dir, "packages")

	tree.Installed("app-misc/other-2", "0", nil)
	tree.Installed("app-misc/local-1", "0", nil)
	fix.write(t, "packages/app-misc/kept-1.gpkg.tar", "")
	fix.write(t, "packages/app-misc/other/other-3-1.gpkg.tar", "")
	fix.write(t, "packages/app-misc/other-2.1.tbz2", "")
	fix.portageSettings(t, "sandbox userpriv\n"+packages+"\n\n\n--usepkg-exclude app-misc/local\n")

	// The versions that have a binary package tell an update to install from a package that never had one.
	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  binpkgs: 1 package without binary package in "+packages+
		"; the host that makes the binary packages builds them\n"+
		"               =app-misc/other-2 (binary packages of 2.1, 3)\n")

	// binary: auto uses them only with their index, as glus update does.
	fix.write(t, "etc/portage/"+confFile, "binary: auto\n")

	got = fix.doctor(t)
	assertContains(t, got.stdout, "\n  skipped    binpkgs: binary is auto, and "+packages+" has no index\n")

	fix.write(t, "packages/Packages", "PACKAGES: 3\n")

	got = fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  binpkgs: 1 package without binary package in ")
}

func TestDoctorLeavesBinaryPackagesThatAreNotMountedAlone(t *testing.T) {
	t.Parallel()

	// The tree is this system's, but the binary packages are shared, and glus update mounts them.
	const packages = "/var/cache/binpkgs"

	fix, _ := doctorFixture(t, "")
	fix.portageSettings(t, "sandbox userpriv buildpkg\n"+packages+"\n\n\n\n")
	fix.shares(t, packages)

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  skipped    binpkgs: "+packages+" is not mounted; glus update mounts it\n")
}

func TestDoctorLeavesOutTheRunsThatUpdateNotEverything(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "min_free_gb: 0\n")
	full := "run-" + time.Now().Add(-10*24*time.Hour).UTC().Format("20060102T150405Z") + "-1"
	fix.write(t, filepath.Join("logs", full, marker), "")
	fix.write(t, filepath.Join("logs", full, summary), successfulUpdate)

	// Neither a run in pretend mode nor one of some packages brings the system up to date.
	assertStatus(t, fix.run(t, "--pretend", noSync, noSec, colorOff, quietFlag), 0)
	assertStatus(t, fix.run(t, packagesOnlyFlag, "app-misc/kept", noSync, noSec, colorOff, quietFlag), 0)

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  update: the last one started ", ", 10 days ago; glus update\n")
}

func TestDoctorFindsTheBinaryPackagesThroughALinkedPkgdir(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	fix.write(t, "storage/binpkgs/app-misc/kept-1.gpkg.tar", "")

	err := os.Symlink(filepath.Join(fix.dir, "storage", "binpkgs"), filepath.Join(fix.dir, "packages"))
	if err != nil {
		t.Fatal(err)
	}

	fix.portageSettings(t, "sandbox userpriv buildpkg\n"+filepath.Join(fix.dir, "packages")+"\n\n\n\n")

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  ok         binpkgs: every installed package has its binary package in ")
}

func TestBuildExclusionsReadTheOptionsAsEmergeDoes(t *testing.T) {
	t.Parallel()

	sources, err := atom.ParseCPV("sys-kernel/gentoo-sources-6.12.1")
	if err != nil {
		t.Fatal(err)
	}

	kernel := atom.Match{CPV: sources, Slot: atom.Slot{Main: "6.12.1", Sub: ""}, Repo: "gentoo"}

	// The quoted list is one word, which emerge splits on blanks; without quotes, only the first atom follows the
	// option, and an unbalanced quote stops emerge.
	for options, want := range map[string]bool{
		"--buildpkg-exclude 'virtual/* sys-kernel/*-sources' --quiet":  true,
		`--buildpkg-exclude="virtual/* sys-kernel/*-sources"`:          true,
		"--buildpkg-exclude='virtual/* sys-kernel/*-sources'":          true,
		"--buildpkg-exclude virtual/* --buildpkg-exclude sys-kernel/*": true,
		"--buildpkg-exclude virtual/* sys-kernel/*-sources":            false,
		"--buildpkg-exclude 'virtual/* sys-kernel/*-sources --quiet":   false,
		"--jobs=2 --buildpkg-exclude":                                  false,
	} {
		excluded := slices.ContainsFunc(emergeExclusions(options, "--buildpkg-exclude"), func(dep atom.Dep) bool {
			return dep.Matches(kernel)
		})
		if excluded != want {
			t.Errorf("emergeExclusions(%q) excludes the kernel sources: %t", options, excluded)
		}
	}
}

func TestDoctorTellsBannedEAPIsAndOlderSlots(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(filepath.Join(portagetest.MainLocation, "metadata", "layout.conf"),
		"masters =\neapis-banned = 5 6\neapis-deprecated = 7\n")
	tree.Installed("app-misc/old-1", "0", map[string]string{"EAPI": "6", "RDEPEND": "dev-lang/python:3.12"})
	tree.Installed("app-misc/older-1", "0", map[string]string{"EAPI": "7"})

	// gcc 13 is left, and selected; python 3.12 is needed by old-1; 3.11 only by an atom that 3.13 satisfies too,
	// or within || ( ), and the world file asks for llvm 18, and for python without a slot, which keeps only the
	// newest.
	for cpv, slot := range map[string]string{
		"sys-devel/gcc-13.2.0": "13", "sys-devel/gcc-14.2.1_p20250101": "14", "dev-lang/python-3.11.9": "3.11",
		"dev-lang/python-3.12.8": "3.12", "dev-lang/python-3.13.1": "3.13", "llvm-core/llvm-18.1.8": "18/18.1",
		"llvm-core/llvm-19.1.7": "19/19.1",
	} {
		tree.Installed(cpv, slot, nil)
	}

	tree.Installed("app-misc/any-1", "0", map[string]string{
		"RDEPEND": ">=dev-lang/python-3.11 || ( dev-lang/python:3.11 dev-lang/python:3.13 )",
	})
	tree.File("/etc/env.d/gcc/config-x86_64-pc-linux-gnu", "CURRENT=x86_64-pc-linux-gnu-13\n")
	tree.File("/etc/env.d/gcc/x86_64-pc-linux-gnu-14", "")
	tree.File("/var/lib/portage/world", "app-misc/old\ndev-lang/python\nllvm-core/llvm:18\n")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  eapi: 1 package built with an EAPI that gentoo bans; 1 with a deprecated EAPI (7); "+
			"emerge --oneshot them again, or update them\n               =app-misc/old-1 (EAPI 6)\n",
		"\n  attention  old-slots: 2 older slots that nothing needs; gcc-config selects gcc 13, not the newest, 14; "+
			"emerge --depclean removes them; gcc-config x86_64-pc-linux-gnu-14\n"+
			"               sys-devel/gcc:13 (13.2.0): nothing installed needs it\n"+
			"               dev-lang/python:3.11 (3.11.9): nothing installed needs it\n"+
			"               dev-lang/python:3.12 (3.12.8): needed by app-misc/old-1\n"+
			"               llvm-core/llvm:18 (18.1.8): the world file asks for it\n")

	// The cross compiler of crossdev, which has no gcc 14, selects its own.
	tree.File("/etc/env.d/gcc/config-x86_64-pc-linux-gnu", "CURRENT=x86_64-pc-linux-gnu-14\n")
	tree.File("/etc/env.d/gcc/config-aarch64-unknown-linux-gnu", "CURRENT=aarch64-unknown-linux-gnu-13\n")

	got = fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  attention  old-slots: 2 older slots that nothing needs; emerge --depclean removes them\n")

	// A user other than root cannot read the world file, which may ask for the slots that nothing installed needs.
	err := os.Chmod(filepath.Join(tree.Dir, "var", "lib", "portage", "world"), 0)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tree.Root().ReadFile("/var/lib/portage/world")
	if err == nil {
		t.Skip("running as root: the world file stays readable")
	}

	got = fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  unknown    old-slots: 3 older slots that no installed package needs; the world file could not be read; "+
			"run it as root\n               sys-devel/gcc:13 (13.2.0): nothing installed needs it\n",
		"\n               llvm-core/llvm:18 (18.1.8): nothing installed needs it\n")
}

func TestDoctorTellsABootWithoutRoomOrNotMounted(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File("/boot/vmlinuz-"+healthyKernel, strings.Repeat("k", 3000))
	tree.File("/boot/initramfs-"+healthyKernel+".img", strings.Repeat("i", 2000))
	// The copy that make install kept when it installed the release again: another release takes no room for it.
	tree.File("/boot/vmlinuz-"+healthyKernel+".old", strings.Repeat("k", 3000))
	tree.File("/boot/vmlinuz-6.6.1-gentoo", strings.Repeat("k", 1000))

	fix.sys.freeSpace = func(string) (float64, error) { return 4096, nil }

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  boot: 4.0K free, and a kernel takes 4.9K; glus kernel clean\n")

	// fstab mounts /boot when the system starts, and it is not mounted.
	tree.File("/etc/fstab", "/dev/sda1 / ext4 defaults 0 1\n/dev/sda2 /boot ext2 defaults 0 2\n")
	fix.write(t, "mountinfo", "22 1 8:1 / "+tree.Dir+" rw - ext4 /dev/sda1 rw\n")

	got = fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  boot: /boot is not mounted, though fstab mounts it when the system "+
		"starts: a kernel installed now goes to the root file system; mount /boot\n")

	// With noauto, the system mounts it only when asked.
	tree.File("/etc/fstab", "/dev/sda2 /boot ext2 noauto 0 2\n")

	got = fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  ok         boot: /boot is not mounted: fstab mounts it only when asked (noauto)\n")
}

// installkernel keeps the copy of a unified kernel image in -old.efi: boot counted it as part of the kernel, and told
// that /boot had no room for another one.
func TestDoctorLeavesOutTheCopyOfAUnifiedKernel(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File("/boot/vmlinuz-"+healthyKernel+".efi", strings.Repeat("k", 3000))
	tree.File("/boot/vmlinuz-"+healthyKernel+"-old.efi", strings.Repeat("k", 3000))

	fix.sys.freeSpace = func(string) (float64, error) { return 4096, nil }

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  ok         boot: 4.0K free, and a kernel takes 2.9K\n")
}

func TestDoctorRejectsWrongUsage(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")

	got := fix.doctor(t, "extra")
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus doctor: unexpected argument extra\n\nusage: glus doctor")

	got = fix.doctor(t, "--help")
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "usage: glus doctor [--json] [--log-dir DIR]")

	fix.setenv("GLUS_MIN_FREE_GB", "lots")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus doctor: Invalid GLUS_MIN_FREE_GB")

	if strings.Contains(got.stdout, "GLUS doctor") {
		t.Errorf("checked: %s", got.stdout)
	}
}

// A user runs glus doctor: the processes of the others cannot be read, and restart told "ok" of them.
func TestRestartIsUnknownWithProcessesThatCannotBeRead(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File("/proc/120/stat", "120 (nginx) S 1 120 120 0\n")
	closedDirectory(t, tree.Dir, "proc/120")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "\n  unknown    restart: no process runs replaced files, but 1 process could not be "+
		"read; run it as root\n")
}

// The timestamp of the tree lies below a directory that cannot be entered: tree told that there is none.
func TestATimestampThatCannotBeReadIsUnknown(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	closedDirectory(t, tree.Dir, filepath.Join(portagetest.MainLocation, "metadata"))

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  unknown    tree: ", "timestamp.chk: permission denied\n")
}

// The list of unread news cannot be read: news told "ok none unread".
func TestNewsThatCannotBeReadAreUnknown(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(filepath.Join(newsDir, "news-gentoo.unread"), "2026-01-01-something\n")
	closedDirectory(t, tree.Dir, newsDir)

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "\n  unknown    news: ", "news-gentoo.unread: permission denied\n")
}

// make.conf has a quote that does not end: free-space told "ok" of the default directories, and binpkgs that FEATURES
// has no buildpkg.
func TestChecksOfUnreadPortageSettingsAreUnknown(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File("/etc/portage/make.conf", "FEATURES=\"buildpkg\nPORTAGE_TMPDIR=/srv/build\n")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "\n  unknown    free-space: could not read Portage settings\n",
		"\n  unknown    binpkgs: could not read Portage settings\n")
}

// The lock cannot be read while glus update runs: update told that the run ended unfinished.
func TestARunIsUnknownWithoutTheLock(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	fix.write(t, "logs/run-20261201T030000Z-42/"+marker, "")
	fix.write(t, "locks/lock", "")
	fix.setenv("GLUS_LOCK_FILE", filepath.Join(fix.dir, "locks", "lock"))
	closedDirectory(t, fix.dir, "locks")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "\n  unknown    update: stat ")
}

// The layout.conf of the main repository cannot be read: eapi told that it bans no EAPI.
func TestTheEAPIsOfAnUnreadLayoutAreUnknown(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.File(filepath.Join(portagetest.MainLocation, "metadata", "layout.conf"), "masters =\neapis-banned = 0\n")
	closedDirectory(t, tree.Dir, filepath.Join(portagetest.MainLocation, "metadata"))

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  unknown    eapi: ", "layout.conf: permission denied\n")
}

// The tree drops the sources of a kernel within weeks: no-ebuild told to remove those of the running one, and of the
// newest one, which external modules are built against.
func TestTheSourcesOfTheKernelsInUseAreNotToRemove(t *testing.T) {
	t.Parallel()

	const newest = "6.12.10-gentoo"

	fix, tree := doctorFixture(t, "")
	tree.File("/boot/vmlinuz-"+newest, "")

	for release, version := range map[string]string{healthyKernel: "6.12.9", newest: "6.12.10", "6.6.1-gentoo": "6.6.1"} {
		sources := "/usr/src/linux-" + release
		tree.File(sources+"/include/config/kernel.release", release+"\n")
		vdbtest.Install(t, tree.Dir, "sys-kernel/gentoo-sources-"+version, version, "dir /usr", "dir /usr/src",
			"dir "+sources)
	}

	got := fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  attention  no-ebuild: 1 package without ebuild, which nothing updates; replace or remove them\n"+
			"               sys-kernel/gentoo-sources-6.6.1\n")

	err := os.RemoveAll(filepath.Join(tree.Dir, "var", "db", "pkg", "sys-kernel", "gentoo-sources-6.6.1"))
	if err != nil {
		t.Fatal(err)
	}

	got = fix.doctor(t)
	assertContains(t, got.stdout,
		"\n  ok         no-ebuild: only the sources of the running kernel or of the newest one have none\n")
}

// Only root enters /boot, as an EFI partition mounted with umask=0077: no-ebuild told a user nothing of the packages
// without ebuild, nor that there was none.
func TestNoEbuildDoesNotNeedBoot(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	closedDirectory(t, tree.Dir, "boot")

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  ok         no-ebuild: every installed package has its ebuild\n")

	tree.Installed("app-misc/gone-1", "0", nil)

	got = fix.doctor(t)
	assertContains(t, got.stdout, "\n  attention  no-ebuild: 1 package without ebuild, which nothing updates; "+
		"whether a kernel in use needs them could not be told: readdir /boot: permission denied; replace or remove "+
		"them\n               app-misc/gone-1\n")
}

func TestDoctorKeepsUncertainKernelSourcesOutOfTheRemovalList(t *testing.T) {
	t.Parallel()

	const pkg = "sys-kernel/gentoo-sources-6.12.9"

	fix, tree := doctorFixture(t, "")
	sources := "/usr/src/linux-" + healthyKernel
	tree.File(sources+"/include/config/kernel.release", healthyKernel+"\n")
	tree.Installed(pkg, "6.12.9", nil)
	// Portage terminates each line. A missing newline leaves even a plausible last path unconfirmed.
	tree.File("/var/db/pkg/"+pkg+"/CONTENTS", "dir /usr\ndir "+sources)

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "\n  unknown    no-ebuild: "+pkg+": malformed CONTENTS line\n")
	assertLacks(t, got.stdout, "replace or remove them")

	tree.Installed("app-misc/gone-1", "0", nil)

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\n  attention  no-ebuild: 1 package without ebuild, which nothing updates; "+
		"whether a kernel in use needs them could not be told: "+pkg+": malformed CONTENTS line; "+
		"replace or remove only the listed packages\n               app-misc/gone-1\n")
	assertLacks(t, got.stdout, "\n               "+pkg+"\n")
}

// The ebuild of an installed package has no metadata, as in an overlay without a cache: no-ebuild told that every
// installed package has its ebuild, which it did not know.
func TestAnEbuildWithoutMetadataIsUnknown(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.Ebuild(portagetest.Main, "app-misc/plain-1", nil)
	tree.Installed("app-misc/plain-1", "0", nil)

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(
		t,
		got.stdout,
		"\n  unknown    no-ebuild: the metadata of the ebuilds of 1 package could not be read\n"+
			"               app-misc/plain-1\n",
	)

	tree.Installed("app-misc/gone-1", "0", nil)

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\n  attention  no-ebuild: 1 package without ebuild, which nothing updates; "+
		"the metadata of the ebuilds of 1 package could not be read: app-misc/plain-1; "+
		"replace or remove only the listed packages\n               app-misc/gone-1\n")
}

// The dependencies of an installed package cannot be read: old-slots told that nothing needs an older slot, and to
// remove it with emerge --depclean.
func TestAnOldSlotIsUnknownWithDependenciesThatCannotBeRead(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	for _, slot := range []string{"3.12", "3.13"} {
		tree.Ebuild(portagetest.Main, "dev-lang/python-"+slot, keywordsStable)
		tree.Installed("dev-lang/python-"+slot, slot, nil)
	}

	tree.File("/var/db/pkg/app-misc/kept-1/RDEPEND", "( dev-lang/python:3.12\n")

	got := fix.doctor(t)
	assertContains(t, got.stdout, "\n  unknown    old-slots: 1 older slot that nothing seems to need: RDEPEND of "+
		"app-misc/kept-1: ")
}

// Portage's registry of preserved libraries is the empty file that its lock leaves, or names libraries that someone
// removed since: Portage counts neither, and preserved-libs told "unknown" and "1 file kept".
func TestPreservedLibsCountsWhatPortageCounts(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")

	for _, registry := range []string{"", `{"dev-libs/old:0": ["dev-libs/old-1", "12", ["/usr/lib64/libold.so.1"]]}`} {
		tree.File(preservedLibs, registry)

		got := fix.doctor(t)
		assertStatus(t, got, cli.ExitOK)
		assertContains(t, got.stdout, "\n  ok         preserved-libs: none\n")
	}
}

// make.profile is a directory of the administrator whose parent is a profile of gentoo that is deprecated: Portage
// warns at each emerge, and profile told "ok".
func TestADeprecatedProfileThatTheProfileInherits(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	profiles := filepath.Join(portagetest.MainLocation, "profiles")

	err := os.Remove(filepath.Join(tree.Dir, makeProfile))
	if err != nil {
		t.Fatal(err)
	}

	tree.File(filepath.Join(makeProfile, "parent"), filepath.Join(profiles, portagetest.Profile)+"\n")
	assertContains(t, fix.doctor(t).stdout, "\n  ok         profile: "+makeProfile+"\n")

	tree.File(filepath.Join(profiles, portagetest.Profile, "deprecated"), "default/linux/amd64/99.0\n")
	assertContains(t, fix.doctor(t).stdout, "\n  attention  profile: "+makeProfile+" inherits "+portagetest.Profile+
		", which is deprecated; inherit default/linux/amd64/99.0 instead\n")

	// Portage does not warn of a profile that another one of the same repository inherits.
	tree.File(filepath.Join(profiles, "custom", "parent"), "../"+portagetest.Profile+"\n")
	tree.File(filepath.Join(makeProfile, "parent"), filepath.Join(profiles, "custom")+"\n")
	assertContains(t, fix.doctor(t).stdout, "\n  ok         profile: "+makeProfile+"\n")

	tree.File(filepath.Join(makeProfile, "deprecated"), "default/linux/amd64/99.0\n")
	assertContains(t, fix.doctor(t).stdout, "\n  attention  profile: "+makeProfile+" is deprecated; ")
}
