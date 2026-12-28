package updatecmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	slowBuild  = "dev-lang/slow-3.1"
	needsSlow  = "app-misc/needs-1"
	otherBuild = "app-misc/new-1"
	// listsThree is an emerge that lists three packages, and what it calls to build them, as Portage does: build runs
	// the phase $2 of the package $1 until it is stopped, or for a moment, and leave writes what glus queue would.
	listsThree = `case " $* " in *" -f "*) exit 0 ;; esac
echo '[ebuild     U  ] dev-lang/slow-3.1:3::gentoo [3.0:3::gentoo] 0 KiB'
echo '[ebuild  N     ] app-misc/needs-1::gentoo 0 KiB'
echo '[ebuild  N     ] app-misc/new-1::gentoo 0 KiB'
build() {
	bash -c 'exec -a "[$1] sandbox" bash -c "sleep $2 & echo \$! >\"\$FAKES/child.pid\"; wait \$!" "$3"' \
		bash "$1" "$3" "/usr/lib/portage/python3.14/ebuild.sh $2"
}
leave() {
	for _ in {1..100}; do
		for file in "$FAKES"/logs/run-2*/command-*.log.skip; do
			[ -f "$file" ] && printf '%s\n' "$@" >"$file" && return
		done
		sleep 0.1
	done
}
failed() {
	echo ">>> Failed to emerge $1"
	echo '*** Resuming merge...'
	echo ' * emerge --keep-going: app-misc/needs-1 dropped because it requires dev-'
	echo ' * lang/slow-3.1'
	echo '[ebuild  N     ] app-misc/new-1::gentoo 0 KiB'
}
list() {
	echo ' * The following 2 packages have failed to build, install, or execute postinst:'
	echo ' *  (dev-lang/slow-3.1:3/3::gentoo, ebuild scheduled for merge)'
	echo ' *  (app-misc/needs-1:0/0::gentoo, ebuild scheduled for merge)'
}
`
	// buildsTheRest builds the package that does not need slow, once this one failed.
	buildsTheRest = `failed dev-lang/slow-3.1
echo '>>> Emerging (1 of 1) app-misc/new-1::gentoo'
build app-misc/new-1 compile 0
echo '>>> Completed (1 of 1) app-misc/new-1::gentoo to /'
`
	stopsSlow = `echo '>>> Emerging (1 of 3) dev-lang/slow-3.1::gentoo'
leave dev-lang/slow-3.1
build dev-lang/slow-3.1 compile 60 && exit 9
`
)

// ended tells whether the process whose number the file name holds is gone.
func (f *fixture) ended(t *testing.T, name string) bool {
	t.Helper()

	pid, err := strconv.Atoi(strings.TrimSpace(f.read(t, name)))
	if err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(processFile(pid, "stat"))

	return err != nil || strings.Contains(string(content), ") Z ")
}

func TestASkippedPackageIsStoppedAndDoesNotFailTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, listsThree+strings.Replace(stopsSlow, "&& exit 9",
		`&& exit 9; cp "$FAKES/child.pid" "$FAKES/slow.pid"`, 1)+buildsTheRest+"list; exit 1")
	fix.copies(t)

	got := fix.run(t, colorOff, packagesOnlyFlag, slowBuild)
	assertStatus(t, got, 0)

	if !fix.ended(t, "slow.pid") {
		t.Error("the build of the skipped package goes on")
	}

	summary := fix.runFile(t, "summary.txt")
	assertContains(t, summary, ": success (exit 0)\n", "\nSkipped with glus queue: "+slowBuild+
		"\nNot built, as they need a skipped package: "+needsSlow+"\n")
	assertLacks(t, summary, "Failures")
	assertContains(t, got.stdout, "[INFO] Skipped with glus queue: "+slowBuild+"\n")
}

// copies adds cp to the programs of the run.
func (f *fixture) copies(t *testing.T) {
	t.Helper()

	path, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}

	f.link(t, "bin/cp", path)
}

// Without the sandbox, as in many containers, Portage runs a phase with "bash -c", and bash runs ebuild.sh in its own
// place: the command line loses the name of the package.
func TestAPackageBuiltWithoutTheSandboxIsSkipped(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.write(t, "ebuild.sh", "sleep 4 &\nwait $!\n")
	fix.behave(t, emergeFn, listsThree+strings.Replace(stopsSlow, "build dev-lang/slow-3.1 compile 60",
		`PORTAGE_BUILDDIR=/var/tmp/portage/dev-lang/slow-3.1 \
	bash -c 'exec -a "[dev-lang/slow-3.1] bash" bash -c "bash $FAKES/ebuild.sh compile"'`, 1)+buildsTheRest+"list; exit 1")

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 0)
	assertContains(t, fix.runFile(t, "summary.txt"), "\nSkipped with glus queue: "+slowBuild+"\n")
}

// emerge wraps at 75 columns what it tells of a package that it drops: before "because" when its name is long, and in
// the middle of the name when it is longer.
func TestADroppedPackageWithALongNameDoesNotFailTheRun(t *testing.T) {
	t.Parallel()

	for name, told := range map[string]string{
		"kde-plasma/plasma-workspace-wallpapers-6.5.4": " * emerge --keep-going: " +
			"kde-plasma/plasma-workspace-wallpapers-6.5.4 dropped'\necho ' * because it requires dev-",
		"dev-python/opentelemetry-exporter-otlp-proto-grpc-1.39.1": " * emerge --keep-going: " +
			"dev-python/opentelemetry-exporter-otlp-proto-'\necho ' * grpc-1.39.1 dropped because it requires dev-",
	} {
		fix := newFixture(t, "")
		fix.behave(t, emergeFn, strings.NewReplacer(
			" * emerge --keep-going: app-misc/needs-1 dropped because it requires dev-", told, needsSlow, name,
		).Replace(listsThree)+stopsSlow+buildsTheRest+"list; exit 1")

		assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 0)
		assertContains(t, fix.runFile(t, "summary.txt"), "\nNot built, as they need a skipped package: "+name+"\n")
	}
}

func TestAPackageThatFailsByItselfFailsTheRunBesideASkippedOne(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, listsThree+stopsSlow+`failed dev-lang/slow-3.1
echo '>>> Emerging (1 of 1) app-misc/new-1::gentoo'
echo ' * ERROR: app-misc/new-1::gentoo failed (compile phase):'
echo ' *   emake failed'
echo '>>> Failed to emerge app-misc/new-1'
list
echo ' *  (app-misc/new-1:0/0::gentoo, ebuild scheduled for merge)'
exit 1`)

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 1)

	summary := fix.runFile(t, "summary.txt")
	assertContains(t, summary, "\n  "+otherBuild+": compile error\n", "\nSkipped with glus queue: "+slowBuild+"\n")
	assertLacks(t, summary, "\n  "+slowBuild+": ")
}

// With --autounmask-continue, emerge tells the changes that it needs, makes them and goes on: nothing failed.
func TestChangesThatEmergeMakesDoNotFailTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, strings.Replace(listsThree, "echo '[ebuild     U",
		"echo 'The following USE changes are necessary to proceed:'\necho '[ebuild     U", 1)+stopsSlow+buildsTheRest+
		"list; exit 1")

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 0)
}

// The list of failed packages gives the version of a binary package with its BUILD_ID, and nothing else does.
func TestADroppedBinaryPackageDoesNotFailTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, strings.NewReplacer(
		"[ebuild  N     ] "+needsSlow, "[binary  N     ] "+needsSlow+"-2",
		"("+needsSlow+":0/0::gentoo, ebuild", "("+needsSlow+"-2:0/0::gentoo, binary",
	).Replace(listsThree)+stopsSlow+buildsTheRest+"list; exit 1")

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 0)
	assertContains(t, fix.runFile(t, "summary.txt"), "\nNot built, as they need a skipped package: "+needsSlow+"\n")
}

// emerge builds nothing of the packages that need one that failed: they have no error to look for.
func TestAPackageThatWasNotBuiltHasNoBuildError(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, listsThree+`echo '>>> Emerging (1 of 3) dev-lang/slow-3.1::gentoo'
echo ' * ERROR: dev-lang/slow-3.1::gentoo failed (compile phase):'
echo ' *   emake failed'
`+buildsTheRest+"list; exit 1")

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 1)
	assertContains(t, fix.runFile(t, "summary.txt"), "\n  "+slowBuild+": compile error\n",
		"\n  "+needsSlow+": not built, as it needs a package that failed\n")
}

// With --keep-going=n, emerge ends with the skipped package and builds none of the others.
func TestASkippedPackageFailsTheRunWhenEmergeLeavesTheOthers(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, listsThree+stopsSlow+"echo '>>> Failed to emerge dev-lang/slow-3.1'; exit 1")

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 1)
}

// With --quiet too, emerge lists nothing.
func TestASkippedPackageFailsTheRunWhenNothingTellsWhatEmergeLeft(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, strings.ReplaceAll(listsThree, "echo '[", ": '[")+stopsSlow+
		"echo '>>> Failed to emerge dev-lang/slow-3.1'; exit 1")

	assertStatus(t, fix.run(t, colorOff, packagesOnlyFlag, slowBuild), 1)
}

func TestAMergeIsNotStopped(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, listsThree+`echo '>>> Emerging (1 of 3) dev-lang/slow-3.1::gentoo'
leave dev-lang/slow-3.1
build dev-lang/slow-3.1 preinst 0.5 || exit 9
echo '>>> Completed (1 of 3) dev-lang/slow-3.1::gentoo to /'`)

	got := fix.run(t, colorOff, packagesOnlyFlag, slowBuild)
	assertStatus(t, got, 0)
	assertContains(t, got.stderr, "[WARN] Merged before it could be skipped: "+slowBuild+"\n")
	assertLacks(t, fix.runFile(t, "summary.txt"), "Skipped with")
}

// Portage tells ">>> Completed" also of a merge that failed, before ">>> Failed to install".
func TestAMergeThatFailedIsNotToldAsMerged(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	fix.behave(t, emergeFn, listsThree+`echo '>>> Emerging (1 of 3) dev-lang/slow-3.1::gentoo'
leave dev-lang/slow-3.1
build dev-lang/slow-3.1 preinst 0.5 || exit 9
echo '>>> Completed (1 of 3) dev-lang/slow-3.1::gentoo to /'
echo '>>> Failed to install dev-lang/slow-3.1, Log file:'
exit 1`)

	got := fix.run(t, colorOff, packagesOnlyFlag, slowBuild)
	assertStatus(t, got, 1)
	assertLacks(t, got.stderr, "Merged before it could be skipped")
}

// The first build stops slow, and glus queue takes it back for the next one.
func TestWhatFailsOnceTakenBackIsTold(t *testing.T) {
	t.Parallel()

	const fails = `
	echo ' * ERROR: %[1]s::gentoo failed (compile phase):'
	echo '>>> Failed to emerge %[1]s'
	exit 1
fi
`

	for name, builds := range map[string]string{
		slowBuild: "sleep 0.3",
		needsSlow: "sleep 0.3; echo '>>> Completed (1 of 2) dev-lang/slow-3.1::gentoo to /'\n" +
			"echo '>>> Emerging (2 of 2) app-misc/needs-1::gentoo'",
	} {
		fix := newFixture(t, "")
		fix.behave(t, emergeFn, listsThree+`
if [ -e "$FAKES/again" ]; then
	echo '>>> Emerging (1 of 2) dev-lang/slow-3.1::gentoo'
	leave ""
	`+builds+fmt.Sprintf(fails, name)+`: >"$FAKES/again"
`+stopsSlow+buildsTheRest+"list; exit 1")

		assertStatus(t, fix.run(t, noSync, noSec, colorOff), 1)

		summary := fix.runFile(t, "summary.txt")
		assertContains(t, summary, "\n  "+name+": compile error\n")
		assertLacks(t, summary, "with glus queue: "+name, "need a skipped package: "+name)
	}
}

func TestALaterBuildSkipsWhatAnEarlierOneDid(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	job := new(job)
	job.set, job.sys = newSettings(nil), fix.sys
	job.run = newRunner(os.Stdout, os.Stderr, fix.env)
	job.run.logs = filepath.Join(fix.dir, "logs", "run-20261228T080000Z-1")
	job.skips = []string{slowBuild}

	fix.write(t, "logs/run-20261228T080000Z-1/"+marker, "")
	fix.behave(t, emergeFn, listsThree+strings.Replace(stopsSlow, "leave dev-lang/slow-3.1\n", "", 1)+buildsTheRest+
		"list; exit 1")

	emerge := filepath.Join(fix.dir, "python-exec", "python3.13", emergeFn)
	if status := job.buildSkipping([]string{emerge, "world"}); status != 0 {
		t.Errorf("status %d", status)
	}

	if !slices.Equal(job.leftOut, []string{slowBuild}) || !slices.Equal(job.unbuilt, []string{needsSlow}) {
		t.Errorf("left out %q, not built %q", job.leftOut, job.unbuilt)
	}
}

func TestAProcessThatDoesNotEndIsKilled(t *testing.T) {
	t.Parallel()

	// No other test may build it: this one looks at every process of the tests.
	const stubborn = "app-misc/stubborn-1"

	cmd := exec.CommandContext(t.Context(), bashFn, "-c",
		`exec -a '[app-misc/stubborn-1] sandbox' bash -c 'trap "" TERM; echo; while :; do sleep 0.05; done' \
			'/usr/lib/portage/python3.14/ebuild.sh test'`)

	ready, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	err = cmd.Start()
	if err != nil {
		t.Fatal(err)
	}

	_, err = ready.Read(make([]byte, 1))
	if err != nil {
		t.Fatal(err)
	}

	watch := new(skipWatch)
	watch.run, watch.stopping, watch.grace = newRunner(os.Stdout, os.Stderr, nil), map[int]stoppingProcess{}, time.Hour
	watch.run.active = os.Getpid()

	if !watch.stop(stubborn) || watch.stop(otherBuild) {
		t.Error("the build is not found by its package")
	}

	watch.killLate()

	if buildsPackage(cmd.Process.Pid, stubborn) {
		watch.grace = 0
		watch.killLate()
	} else {
		t.Error("the build was killed before its time")
	}

	err = cmd.Wait()
	if err == nil || err.Error() != "signal: killed" {
		t.Errorf("the build ended with %v", err)
	}
}
