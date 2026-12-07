package updatecmd

import (
	"strings"
	"testing"
)

const (
	outOfMemory    = "The OOM killer killed 2 processes during the build"
	alone          = "--jobs=1"
	lowerMakeopts  = "lower MAKEOPTS for the package that failed in /etc/portage/package.env"
	memorySummary  = "Out of memory during the builds: the OOM killer killed "
	parallelOption = "--jobs=4 --load-average=8"
)

// oomFixture is a system whose first build fails, while the OOM killer kills two processes when oom is set, and
// whose emerge builds packages in parallel by default when defaults says so. A build without packages in
// parallel passes.
func oomFixture(t *testing.T, defaults string, oom bool) *fixture {
	t.Helper()

	fix := newFixture(t, "")
	fix.sys.root = fix.dir + "/root"
	fix.write(t, "root/proc/vmstat", "nr_free_pages 1\noom_kill 3\n")

	kill := ""
	if oom {
		kill = `printf 'nr_free_pages 1\noom_kill 5\n' >"$FAKES/root/proc/vmstat"`
	}

	fix.behave(t, emergeFn, `printf 'Fake emerge: %s\n' "$*"
case " $* " in *" `+alone+` "*) exit 0 ;; esac
if [ "$1 $2" = "-v -1" ] && [ ! -e "$FAKES/built" ]; then
	: >"$FAKES/built"
	`+kill+`
	exit 1
fi`)
	fix.behave(t, "portageq", `case "$1 $2" in
get_repo_path*) printf '/var/db/repos/gentoo\n' ;;
'envvar EMERGE_DEFAULT_OPTS') printf -- '%s\n' '`+defaults+`' ;;
*) exit 1 ;;
esac`)

	return fix
}

// builtAlone are the builds of the run without packages in parallel.
func builtAlone(t *testing.T, fix *fixture) []string {
	t.Helper()

	var builds []string

	for _, call := range fix.calls(t, emergeFn) {
		if strings.Contains(call, " "+alone) {
			builds = append(builds, call)
		}
	}

	return builds
}

func TestTheRetryOfNamedPackagesKeepsThemLast(t *testing.T) {
	t.Parallel()

	// The packages follow "--": an option after them would be a package too.
	fix := oomFixture(t, parallelOption, true)

	assertStatus(t, fix.run(t, packagesOnlyFlag, "sys-libs/readline", noSec, colorOff, quietFlag), 0)

	if builds := builtAlone(t, fix); len(builds) != 1 || !strings.HasSuffix(builds[0], " -- sys-libs/readline") {
		t.Errorf("built alone %q", builds)
	}
}

func TestABuildThatRanOutOfMemoryIsBuiltAgainWithoutPackagesInParallel(t *testing.T) {
	t.Parallel()

	fix := oomFixture(t, parallelOption, true)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 0)
	assertContains(t, got.stderr, outOfMemory+"; building again without packages in parallel")
	assertContains(t, got.stdout, memorySummary+"2 processes, and glus built again without packages in parallel; "+
		"lower MAKEOPTS for the heaviest packages in /etc/portage/package.env\n")
	assertContains(t, fix.runFile(t, "retries.log"),
		"Build retry without packages in parallel after exit 1 and 2 processes killed by the OOM killer\n")

	// Only the build that failed: MAKEOPTS stays that of each package.
	if builds := builtAlone(t, fix); len(builds) != 1 || !strings.HasSuffix(builds[0], " --jobs=1 -u portage") {
		t.Errorf("built alone %q", builds)
	}
}

func TestASerialBuildThatRanOutOfMemoryTellsToLowerMakeopts(t *testing.T) {
	t.Parallel()

	// The last --jobs wins.
	fix := oomFixture(t, parallelOption+" --jobs 1", true)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 1)
	assertContains(t, got.stderr, outOfMemory+": "+lowerMakeopts)
	assertContains(t, got.stdout, memorySummary+"2 processes; lower MAKEOPTS")

	if builds := builtAlone(t, fix); len(builds) != 0 {
		t.Errorf("built alone %q", builds)
	}
}

func TestAFailedBuildWithEnoughMemoryIsNotBuiltAgain(t *testing.T) {
	t.Parallel()

	for _, root := range []string{"", "no-vmstat"} {
		fix := oomFixture(t, parallelOption, false)
		if root != "" {
			fix.sys.root = fix.dir + "/" + root
		}

		got := fix.run(t, noSync, noSec, colorOff, quietFlag)
		assertStatus(t, got, 1)
		assertLacks(t, got.stdout+got.stderr, "OOM", "memory")

		if builds := builtAlone(t, fix); len(builds) != 0 {
			t.Errorf("%q: built alone %q", root, builds)
		}
	}
}

func TestParallelBuildsAreToldFromTheOptions(t *testing.T) {
	t.Parallel()

	for options, want := range map[string]bool{
		"":                        false,
		"--jobs=4":                true,
		"--jobs=1":                false,
		"--jobs 3 --keep-going":   true,
		"-j2":                     true,
		"-j 1":                    false,
		"--jobs world":            true,
		"-uDN --jobs":             true,
		"--jobs=8 --jobs=1 world": false,
		"--load-average=4":        false,
	} {
		if got := parallelBuilds(strings.Fields(options)); got != want {
			t.Errorf("%q: %v, want %v", options, got, want)
		}
	}
}

func TestLineNumberTakesTheFirstLineWithANumber(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]int{
		"Name:\tsh\nPPid:\t42\nTracerPid:\t0\n": 42,
		"PPid: none\n  PPid:  7  \n":            7,
		"Tgid:\t1\n":                            -1,
	} {
		number, found := lineNumber(text, "PPid:")
		if found != (want >= 0) || found && number != want {
			t.Errorf("lineNumber(%q) = %d, %t; want %d", text, number, found, want)
		}
	}
}
