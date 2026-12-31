package updatecmd

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	fullFlag    = "--full"
	planStep    = "[INFO] Plan step: "
	planCommand = "[INFO] Plan command: "
	rustBin     = "dev-lang/rust-bin"
	securitySet = "@security"
	onlyMode    = "only"
)

// planned are the lines of a plan that begin with prefix, without it.
func planned(out, prefix string) []string {
	var found []string

	for line := range strings.Lines(out) {
		if rest, isIt := strings.CutPrefix(strings.TrimSuffix(line, "\n"), prefix); isIt {
			found = append(found, rest)
		}
	}

	return found
}

// commandWith is the planned command that contains part.
func commandWith(t *testing.T, out, part string) string {
	t.Helper()

	for _, command := range planned(out, planCommand) {
		if strings.Contains(command, part) {
			return command
		}
	}

	t.Fatalf("no command with %q in:\n%s", part, out)

	return ""
}

// emergePath is the emerge that the fixtures' python-exec has.
func emergePath(fix *fixture) string {
	return filepath.Join(fix.dir, "python-exec", "python3.13", "emerge")
}

func TestPackagesOnlyPlanLeavesTheMaintenanceOut(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "clean: true\nlive: true\ngo: true\nmodules: true\n"+
		"hooks:\n  before_sync: emaint\n  after_compile: emaint\n")
	got := fix.run(t, planFlag, colorOff, "--packages-only", rustBin)

	assertStatus(t, got, 0)

	if steps := planned(got.stdout, planStep); !slices.Equal(steps, []string{"Update selected packages: " + rustBin}) {
		t.Fatalf("steps %q", steps)
	}

	commands := planned(got.stdout, planCommand)
	if len(commands) != 2 {
		t.Fatalf("commands %q", commands)
	}

	for _, command := range commands {
		if !strings.HasPrefix(command, emergePath(fix)+" ") || !strings.HasSuffix(command, " -u -- "+rustBin+" ") {
			t.Errorf("command %q", command)
		}
	}
}

func TestSetsAreUpdatedWhenChosen(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want, lack string
		args       []string
	}{
		{"-u @security ", "@live-rebuild", nil},
		{"-u --deep --with-bdeps=y @golang-rebuild ", securitySet, []string{noSec, "--go"}},
		{"Skipped: No package builds kernel modules", securitySet, []string{noSec, "--modules"}},
		{
			"-u --deep --with-bdeps=y app-test/pkg @security @golang-rebuild \n",
			"@live",
			[]string{"-p", "app-test/pkg", "-gm"},
		},
		{"@live-rebuild ", "Update sets", []string{noSec, "--live"}},
		{"-u portage ", "Update sets", []string{noSec}},
		{"-uDN world --complete-graph=y --with-bdeps=y ", securitySet, []string{worldFlag}},
		{"-ueDN world --complete-graph=y --with-bdeps=y ", "@live-rebuild", []string{fullFlag, "-l"}},
	} {
		fix := newFixture(t, "")
		vdbtest.Dir(t, fix.sys.root, vdb.DatabaseDir)
		got := fix.run(t, append([]string{planFlag, colorOff}, test.args...)...)

		assertStatus(t, got, 0)
		assertContains(t, got.stdout, test.want, "@preserved-rebuild")
		assertLacks(t, got.stdout, test.lack)
	}
}

func TestSelectedUpdatePassesDependencyOptionsToFetchAndBuild(t *testing.T) {
	t.Parallel()

	for _, deep := range []string{"--deep", "-D"} {
		fix := newFixture(t, "")
		fix.setenv("EMERGE_OPTS", "--with-bdeps=n")
		got := fix.run(t, packagesOnlyFlag, rustBin, deep, "--with-bdeps=y", colorOff, quietFlag)

		assertStatus(t, got, 0)

		calls := fix.calls(t, emergeFn)
		if len(calls) != 2 {
			t.Fatalf("emerge calls %v; want fetch and build", calls)
		}

		for _, call := range calls {
			assertContains(t, call, "--with-bdeps=n --deep --with-bdeps=y", "-u -- "+rustBin)
		}
	}
}

func TestBuildDependencyChoiceOverridesSetDefaults(t *testing.T) {
	t.Parallel()

	for _, target := range []string{"--go", worldFlag, fullFlag} {
		fix := newFixture(t, "")
		got := fix.run(t, planFlag, target, "--with-bdeps", "n", noSec, colorOff)

		assertStatus(t, got, 0)
		assertContains(t, got.stdout, "--with-bdeps=n")
		assertLacks(t, got.stdout, "--with-bdeps=y")
	}
}

func TestDependencyOptionsRejectInvalidValues(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	got := fix.run(t, packagesOnlyFlag, rustBin, "--with-bdeps=invalid", colorOff)
	assertStatus(t, got, 2)

	if calls := fix.calls(t, emergeFn); len(calls) != 0 {
		t.Errorf("invalid options ran emerge: %v", calls)
	}
}

func TestEmaintRepairsOnlyOutsidePretend(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ option, action, other string }{
		{noSec, "--fix", "--check"}, {pretendFlag, "--check", "--fix"},
	} {
		fix := newFixture(t, "")
		got := fix.run(t, planFlag, colorOff, test.option)

		assertStatus(t, got, 0)
		assertContains(t, got.stdout, "glus world "+test.action+" \n", "emaint "+test.action+" --yes merges \n")
		assertLacks(t, got.stdout, "emaint "+test.other, "glus world "+test.other)
	}
}

// glus world exits 1 when it retains selections for review: a note, as emaint world gave none, and not a failure
// of the run, which tells neither an error nor the end of its output for it. Its other failures still fail it.
func TestRetainedWorldSelectionsDoNotFailTheRun(t *testing.T) {
	t.Parallel()

	const retained = "app-misc/gone: no visible ebuilds"

	for _, test := range []struct{ exit, want int }{{1, 0}, {3, 3}} {
		fix := newFixture(t, "")
		fix.behave(t, glusFn, `[ "$1" != world ] || { echo '`+retained+`'; exit `+strconv.Itoa(test.exit)+`; }`)

		got := fix.run(t, noSync, noSec, colorOff, quietFlag)
		assertStatus(t, got, test.want)

		steps := fix.runFile(t, "steps.tsv")
		if test.want == 0 {
			assertContains(t, got.stderr, "[WARN] glus world retains selections for review")
			assertLacks(t, got.stderr, "[ERROR]", retained)
			assertLacks(t, steps, "\tfailed\t")
		} else {
			assertContains(t, got.stderr, "[ERROR] Command failed (exit 3): ", retained)
			assertContains(t, steps, "\tfailed\t3\t")
		}
	}
}

// The status of a command that could not start is that of glus world with selections to review.
func TestAWorldReviewThatDoesNotRunFails(t *testing.T) {
	t.Parallel()

	run, _, stderr := testRunner(t)
	run.logs = filepath.Join(run.logs, "missing")

	status := newJob(newSettings(nil), newFixture(t, "").sys, run, io.Discard).maintainWorld()
	if status != refused || strings.Contains(stderr.String(), "retains") {
		t.Errorf("maintainWorld() = %d, %q", status, stderr)
	}
}

func TestPerlFollowsTheBinaryModeThatApplies(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		mode             string
		index, skipped   bool
		revdepUsesBinary bool
	}{
		{no, true, false, false},
		{yes, true, false, true},
		{onlyMode, false, true, false},
		{auto, true, false, true},
		{auto, false, false, false},
		{autoOnly, true, true, false},
		{autoOnly, false, false, false},
	} {
		fix := newFixture(t, "")
		withPackages(t, fix, test.index)
		fix.setenv("EMERGE_OPTS", "--jobs=2")

		got := fix.run(t, planFlag, colorOff, "--binary", test.mode, "--exclude", "app-test/pkg")
		assertStatus(t, got, 0)

		if skipped := strings.Contains(got.stdout, "Binary-only policy"); skipped != test.skipped {
			t.Errorf("%+v: skipped %v", test, skipped)
		}

		if !test.skipped {
			perl := commandWith(t, got.stdout, perlCall)
			assertContains(t, perl, fix.sys.glus+" perl-cleaner -- -v --fail-clean=y --ask=n --color n "+
				"--exclude=app-test/pkg --jobs=2 ")
			assertLacks(t, perl, " -k", " -K")
		}

		revdep := commandWith(t, got.stdout, revdepCall)
		if strings.Contains(revdep, " -k ") != test.revdepUsesBinary {
			t.Errorf("%+v: %s", test, revdep)
		}
	}
}

// withPackages makes PKGDIR of the fixture's Portage hold an index of binary packages, or none.
func withPackages(t *testing.T, fix *fixture, index bool) {
	t.Helper()

	if index {
		fix.write(t, "packages/Packages", "PACKAGES: 1\n")
	}

	fix.setenv(pkgdirVar, filepath.Join(fix.dir, "packages"))
}

func TestPretendingShowsWhatThePerlAndLibraryRebuildsWouldBuild(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, pretendFlag, "--qcheck"), 0)

	calls := strings.Join(fix.calls(t, glusFn), "\n")
	assertContains(t, calls, perlCall+" -p -- ", revdepCall+" -p -- ")
	// glus qcheck builds nothing to show, and reads every installed file.
	assertLacks(t, calls, glusFn+" qcheck")

	// A Perl that cannot be updated, as when packages that need the old one have no ebuild left, fails the pretend
	// run as it fails the real one.
	fix = newFixture(t, "")
	fix.behave(t, glusFn, `[ "$1" != perl-cleaner ] || exit 1`)
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, pretendFlag), 1)
}

func TestRebuildersShareTheOptionsOfTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.setenv("EMERGE_OPTS", "--jobs=2 --load-average=4")

	got := fix.run(t, planFlag, colorOff, "--binary", onlyMode, pretendFlag, "--exclude", "sys-devel/* app-test/pkg")
	assertStatus(t, got, 0)
	assertContains(t, commandWith(t, got.stdout, "@preserved-rebuild"), " --color n --exclude=sys-devel/\\* "+
		"--exclude=app-test/pkg --jobs=2 --load-average=4 -K -p @preserved-rebuild ")

	fix = newFixture(t, "")
	got = fix.run(t, planFlag, colorOff, "--exclude", "sys-kernel/gentoo* sys-kernel/bliss-kernel-bin")
	assertStatus(t, got, 0)

	// glus perl-cleaner and glus revdep get the exclusions of the run.
	for _, tool := range []string{perlCall, revdepCall} {
		assertContains(t, commandWith(t, got.stdout, tool), "--exclude=sys-kernel/gentoo\\*",
			"--exclude=sys-kernel/bliss-kernel-bin")
	}
}

func TestStepsRecordedAreThoseOfThePlan(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "hooks:\n  before_compile: emaint\n")
	plan := fix.run(t, planFlag, noSync, noSec, colorOff)
	done := fix.run(t, noSync, noSec, colorOff, quietFlag)

	assertStatus(t, plan, 0)
	assertStatus(t, done, 0)

	titles := planned(plan.stdout, planStep)

	var recorded []string
	for line := range strings.Lines(fix.runFile(t, "steps.tsv")) {
		recorded = append(recorded, strings.Split(strings.TrimSuffix(line, "\n"), "\t")[4])
	}

	if len(titles) != len(recorded) {
		t.Fatalf("planned %q, recorded %q", titles, recorded)
	}

	for index, title := range titles {
		if recorded[index] != title && !strings.HasPrefix(recorded[index], title+" (") {
			t.Errorf("step %d: planned %q, recorded %q", index, title, recorded[index])
		}
	}
}

func TestFetchOnlyDownloads(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	got := fix.run(t, "-f", noSync, colorOff, quietFlag, "--binary", onlyMode)
	assertStatus(t, got, 0)

	for _, call := range fix.calls(t, emergeFn) {
		if !strings.HasPrefix(call, "emerge -f -1 ") || !strings.Contains(call, " -K ") {
			t.Errorf("call %q", call)
		}
	}

	if calls := fix.calls(t, "etc-update", "binutils-config", glusFn); len(calls) > 0 {
		t.Errorf("a download changed the system: %q", calls)
	}
}

func TestARegularRunMergesThePortageConfiguration(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	if !slices.Contains(fix.calls(t, "etc-update"), "etc-update --automode -5 /etc/portage") {
		t.Fatalf("calls %q", fix.calls(t, "etc-update"))
	}
}

func TestTargetedRunRunsTheSelectedPackagesAlone(t *testing.T) {
	t.Parallel()

	for _, status := range []int{0, 2} {
		fix := newFixture(t, "")
		fix.setenv("MOCK_EXIT", strconv.Itoa(status))

		assertStatus(t, fix.run(t, packagesOnlyFlag, rustBin, "--clean", colorOff, quietFlag), status)

		steps := strings.Split(strings.TrimSuffix(fix.runFile(t, "steps.tsv"), "\n"), "\n")
		if len(steps) != 1 ||
			strings.Split(steps[0], "\t")[1] != map[bool]string{true: stepFailed, false: stepCompleted}[status != 0] {
			t.Errorf("steps %q", steps)
		}

		commands := strings.Split(strings.TrimSuffix(fix.runFile(t, "commands.tsv"), "\n"), "\n")
		if len(commands) != map[bool]int{true: 1, false: 2}[status != 0] {
			t.Errorf("commands %q", commands)
		}

		if calls := fix.calls(t, "emaint", "binutils-config", glusFn); len(calls) > 0 {
			t.Errorf("calls %q", calls)
		}
	}
}

func TestSystemFallsBackToABasicUpdateAfterAFailure(t *testing.T) {
	t.Parallel()

	for _, fails := range []bool{false, true} {
		fix := newFixture(t, "")
		if fails {
			fix.behave(t, emergeFn, `case " $* " in *" -v "*" -uDN system "*) exit 1 ;; esac`)
		}

		assertStatus(t, fix.run(t, "--system", noSync, noSec, colorOff, quietFlag), 0)

		calls := strings.Join(fix.calls(t, emergeFn), "\n")
		if fallback := strings.Contains(calls, " -u system"); fallback != fails {
			t.Errorf("fails %v: calls\n%s", fails, calls)
		}
	}
}

// failingFetch makes the downloads of emerge fail with status until the call succeeds, and counts them.
func failingFetch(t *testing.T, fix *fixture, status, succeedsAt int, output string) {
	t.Helper()

	fix.behave(t, emergeFn, fmt.Sprintf(`[ "$1" = -f ] || exit 0
count=$(($(cat "$FAKES/fetches" 2>/dev/null || echo 0) + 1))
echo "$count" >"$FAKES/fetches"
[ "$count" -ge %d ] && exit 0
printf '%%s\n' %q
exit %d`, succeedsAt, output, status))
}

func TestFetchIsRetriedAfterAFailureThatMayPass(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		output                      string
		status, succeedsAt, fetches int
		want, retries               int
	}{
		{"", 1, 99, 3, 1, 2},
		{"", 1, 2, 2, 0, 1},
		{"", 2, 99, 1, 2, 0},
		{"", 126, 99, 1, 126, 0},
		{"", 127, 99, 1, 127, 0},
		{"", 130, 99, 1, 130, 0},
		{"", 143, 99, 1, 143, 0},
		{"!!! x is not a valid package atom.", 1, 99, 1, 1, 0},
		// An invalid atom of /etc/portage is left out, and keeps no download from passing another time.
		{"--- Invalid atom in /etc/portage/package.mask/local: dev-libs/foo-1.2", 1, 2, 2, 0, 1},
		{"emerge: error: unrecognized arguments: -z", 1, 99, 1, 1, 0},
	} {
		fix := newFixture(t, "")
		failingFetch(t, fix, test.status, test.succeedsAt, test.output)

		got := fix.run(t, noSync, noSec, colorOff, quietFlag, "--fetch-attempts", "3", "--fetch-delay", "0")
		assertStatus(t, got, test.want)

		if fetches := strings.TrimSpace(fix.read(t, "fetches")); fetches != strconv.Itoa(test.fetches) {
			t.Errorf("%+v: %s fetches", test, fetches)
		}

		if retries := strings.Count(got.stderr, "] Fetch attempt "); retries != test.retries {
			t.Errorf("%+v: %d retries:\n%s", test, retries, got.stderr)
		}

		if test.retries > 0 {
			assertContains(t, got.stderr, "Fetch attempt 1/3 failed; retrying in 0s")
			assertContains(
				t,
				fix.runFile(t, "retries.log"),
				fmt.Sprintf("Fetch retry after exit %d; delay 0s\n", test.status),
			)
		}

		if test.want != 0 {
			assertContains(t, got.stderr, "Failed to fetch packages: -u portage ")
		}
	}
}

func TestSyncIsRetriedOnce(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ status, succeedsAt, syncs, want int }{
		{1, 2, 2, 0}, {1, 99, 2, 1}, {2, 99, 1, 2}, {127, 99, 1, 127}, {130, 99, 1, 130},
	} {
		fix := newFixture(t, "")
		fix.behave(t, "emaint", fmt.Sprintf(`[ "$*" = "-a sync" ] || exit 0
count=$(($(cat "$FAKES/syncs" 2>/dev/null || echo 0) + 1))
echo "$count" >"$FAKES/syncs"
[ "$count" -ge %d ] || exit %d`, test.succeedsAt, test.status))

		got := fix.run(t, "--sync", noSec, colorOff, quietFlag)
		assertStatus(t, got, test.want)

		if syncs := strings.TrimSpace(fix.read(t, "syncs")); syncs != strconv.Itoa(test.syncs) {
			t.Errorf("%+v: %s syncs", test, syncs)
		}

		if retried := strings.Contains(got.stderr, "Sync failed; retrying once"); retried != (test.syncs == 2) {
			t.Errorf("%+v: retried %v", test, retried)
		}
	}
}

func TestHooksRunWithTheirArgumentsAndAPlanDoesNotRunThem(t *testing.T) {
	t.Parallel()

	fix := newFixture(t,
		`hooks:
  before_compile: emaint "two words" 'single quoted' escaped\ space "" literal* $UNSET
`)
	fix.behave(t, "emaint", `[ "$1" = "two words" ] && printf '<%s>\n' "$@" >"$FAKES/hook"`)

	assertStatus(t, fix.run(t, planFlag, noSync, noSec, colorOff), 0)

	if hook := fix.read(t, "hook"); hook != "" {
		t.Fatalf("a plan ran the hook: %q", hook)
	}

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	hook := fix.read(t, "hook")
	if hook != "<two words>\n<single quoted>\n<escaped space>\n<>\n<literal*>\n<$UNSET>\n" {
		t.Fatalf("hook got %q", hook)
	}
}

func TestSettingsCannotRunCode(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ file, conf string }{
		{confFile, "exclude: $(touch \"$FAKES/ran\")"},
		{confFile, "exclude:\n  - \"$(touch ran)\""},
		{confFile, "hooks:\n  after_sync: '`touch ran`'"},
		{confFile, "environment:\n  EMERGE_OPTS: $(touch ran)"},
		{confFile, "touch ran"},
		{legacyConfFile, "GLUS_EXCLUDE=$(touch \"$FAKES/ran\")"},
		{legacyConfFile, "GLUS_EXCLUDE=\"$(touch ran)\""},
		{legacyConfFile, "GLUS_EXCLUDE=`touch ran`"},
		{legacyConfFile, "touch ran"},
	} {
		fix := newFixture(t, test.conf)
		if test.file == legacyConfFile {
			fix.legacy(t, test.conf)
		}

		got := fix.run(t, planFlag, colorOff)

		assertStatus(t, got, 2)
		assertContains(t, got.stderr, "[ERROR] ", filepath.Join(fix.dir, "etc", "portage", test.file))

		if fix.exists("ran") {
			t.Fatalf("%q ran", test.conf)
		}
	}
}

const (
	cleanDistfiles = ecleanCall + " distfiles"
	cleanPackages  = ecleanCall + " packages"
)

func TestCleanRemovesUnusedPackagesAndArchives(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		mode       string
		want, lack []string
		binary     bool
	}{
		{
			mode: "", binary: false, lack: []string{cleanPackages},
			want: []string{" --depclean", cleanDistfiles},
		},
		{
			mode: "", binary: true, lack: nil,
			want: []string{" --depclean", cleanPackages, cleanDistfiles},
		},
		{
			mode: pretendFlag, binary: false, lack: []string{cleanDistfiles},
			want: []string{ecleanCall + " -p distfiles"},
		},
	} {
		fix := newFixture(t, "")
		withPackages(t, fix, test.binary)

		args := []string{noSync, noSec, colorOff, quietFlag, "--clean"}
		if test.binary {
			args = append(args, "--binary", yes)
		}

		if test.mode != "" {
			args = append(args, test.mode)
		}

		assertStatus(t, fix.run(t, args...), 0)

		calls := strings.Join(fix.calls(t, emergeFn, glusFn), "\n")
		assertContains(t, calls, test.want...)
		assertLacks(t, calls, test.lack...)
	}
}

func TestSystemdIsReexecutedWhenAnotherVersionIsInstalled(t *testing.T) {
	t.Parallel()

	// systemctl tells the installed version, and the manager the one that runs.
	installed := `case "$1" in --version) echo "systemd 258 (258.1)"; echo "+PAM +AUDIT" ;; show) echo "$RUNNING" ;; `

	for _, test := range []struct {
		systemctl, emerge string
		reexec            bool
		status            int
	}{
		{installed + `esac`, "", true, 0},
		{strings.Replace(installed, `"$RUNNING"`, "258.1", 1) + `esac`, "", false, 0},
		{strings.Replace(installed, `"$RUNNING"`, `""`, 1) + `esac`, "", false, 0},
		{installed + `daemon-reexec) exit 3 ;; esac`, "", true, 3},
		// A run that merged systemd and then failed re-executes it all the same.
		{installed + `esac`, `case "$*" in *' world '*) [ "$1" = -f ] || exit 1 ;; esac`, true, 1},
	} {
		fix := newFixture(t, "")
		fix.write(t, "no-systemd/.keep", "")
		fix.behave(t, "systemctl", strings.Replace(test.systemctl, `"$RUNNING"`, "257.9", 1))

		args := []string{noSync, noSec, colorOff, quietFlag}

		if test.emerge != "" {
			fix.behave(t, emergeFn, test.emerge)

			args = append(args, worldFlag)
		}

		got := fix.run(t, args...)
		assertStatus(t, got, test.status)

		calls := fix.calls(t, "systemctl")
		if reexec := slices.Contains(calls, "systemctl daemon-reexec"); reexec != test.reexec {
			t.Errorf("%q: calls %q", test.systemctl, calls)
		}
	}

	// Without systemd running, systemctl is not asked.
	fix := newFixture(t, "")
	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	if calls := fix.calls(t, "systemctl"); len(calls) > 0 {
		t.Errorf("calls %q", calls)
	}
}

func TestMissingCryptHeadersAreInstalled(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.sys.cryptHeader = filepath.Join(fix.dir, "missing-crypt.h")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	if !slices.ContainsFunc(fix.calls(t, emergeFn), func(call string) bool {
		return strings.HasSuffix(call, " -1u sys-libs/libxcrypt")
	}) {
		t.Errorf("calls %q", fix.calls(t, emergeFn))
	}
}

func TestChangeVersionsSkipsReexecWhenVersionCommandFails(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.write(t, "no-systemd/.keep", "")
	fix.behave(t, "systemctl", `case "$1" in --version) exit 1;; show) echo "257.9";; esac`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	if slices.ContainsFunc(fix.calls(t, "systemctl"), func(call string) bool {
		return strings.Contains(call, "daemon-reexec")
	}) {
		t.Fatalf("spurious daemon-reexec when systemctl --version failed: %q", fix.calls(t, "systemctl"))
	}
}
