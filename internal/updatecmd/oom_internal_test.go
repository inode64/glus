package updatecmd

import (
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/portage/portagetest"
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

	return oomFixtureEnding(t, defaults, oom, "exit 1")
}

// oomFixtureEnding is oomFixture with a first build that ends as ending tells.
func oomFixtureEnding(t *testing.T, defaults string, oom bool, ending string) *fixture {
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
	`+ending+`
fi`)
	fix.write(t, "root/etc/portage/make.conf", "EMERGE_DEFAULT_OPTS=\""+defaults+"\"\n")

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

func TestABuildWhoseEmergeRanOutOfMemoryIsBuiltAgain(t *testing.T) {
	t.Parallel()

	fix := oomFixtureEnding(t, parallelOption, true, `kill -KILL "$$"`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
	assertContains(t, fix.runFile(t, "retries.log"), "after exit 137 and 2 processes killed by the OOM killer\n")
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

const (
	kernelLogFile = "/dev/kmsg"
	heavy         = "app-misc/heavy-1"
	light         = "app-misc/light-1"
)

// compilerKilled is what Linux tells in /dev/kmsg when it kills a compiler of the account portage, which has 4 GiB of
// the 12 GiB of the builds.
func compilerKilled(t *testing.T) string {
	t.Helper()

	content, err := os.ReadFile("testdata/kmsg-compiler.txt")
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

// otherKilled is what it tells when a program of another account, in a cgroup with a limit, takes too much.
func otherKilled(t *testing.T) string {
	t.Helper()

	content, err := os.ReadFile("testdata/kmsg-other.txt")
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

// killedFixture is a system whose emerge builds the packages heavy and light at once, while the kernel tells records
// and counts kills. heavy fails unless status is 0. Its MAKEOPTS has 12 jobs, and that of heavy 8.
func killedFixture(t *testing.T, defaults, records string, kills, status int) *fixture {
	t.Helper()

	fix := newFixture(t, "")
	tree := portagetest.New(t)
	fix.sys.root = tree.Dir

	for _, name := range []string{heavy, light} {
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stableKeyword})
	}

	for name, content := range map[string]string{
		"/etc/passwd": "root:x:0:0::/root:/bin/sh\nportage:x:250:250::/var/tmp:/bin/false\n" +
			"someone:x:1000:1000::/home:/bin/sh\n",
		"/etc/portage/make.conf":      "MAKEOPTS=\"-j12 -l12\"\nEMERGE_DEFAULT_OPTS=\"" + defaults + "\"\n",
		"/etc/portage/package.env":    "app-misc/heavy:0 heavy.conf\n",
		"/etc/portage/env/heavy.conf": "MAKEOPTS=\"${MAKEOPTS} -j8\"\n",
		"/proc/vmstat":                "oom_kill 3\n",
		"/proc/self/cgroup":           "0::/system/glus\n",
		// What the kernel told before the build is not of it.
		kernelLogFile: compilerKilled(t),
		"/records":    records,
	} {
		tree.File(name, content)
	}

	ended := ">>> Completed (1 of 2) " + heavy + "::gentoo"
	if status != 0 {
		ended = ">>> Failed to emerge " + heavy + ", Log file:"
	}

	fix.behave(t, emergeFn, `case " $* " in
*" --jobs=1 "*) exit 0 ;;
*" -f "*) ;;
*" -- app-misc/heavy app-misc/light "*)
	echo ">>> Emerging (1 of 2) `+heavy+`::gentoo"
	printf '>>> Jobs: 0 of 2 complete\r\033[32m>>>\033[0m Emerging (\033[33m2\033[0m of 2) `+light+`::gentoo\n'
	cat "`+tree.Dir+`/records" >>"`+tree.Dir+kernelLogFile+`"
	echo "oom_kill `+strconv.Itoa(3+kills)+`" >"`+tree.Dir+`/proc/vmstat"
	echo "`+ended+`"
	echo ">>> Completed (2 of 2) `+light+`::gentoo"
	exit `+strconv.Itoa(status)+` ;;
esac`)

	return fix
}

// killedRun runs the fixture for its two packages.
func killedRun(t *testing.T, fix *fixture, status int) outcome {
	t.Helper()

	got := fix.run(t, packagesOnlyFlag, "app-misc/heavy app-misc/light", noSec, colorOff, quietFlag)
	assertStatus(t, got, status)

	return got
}

func TestTheSummaryTellsWhatRanOutOfMemoryAndTheJobsToGiveIt(t *testing.T) {
	t.Parallel()

	got := killedRun(t, killedFixture(t, "", compilerKilled(t)+compilerKilled(t), 2, 1), 1)

	assertContains(t, got.stderr, outOfMemory+": "+lowerMakeopts)
	assertContains(t, got.stdout, memorySummary+"2 processes; lower MAKEOPTS for the heaviest packages in "+
		"/etc/portage/package.env\n"+
		"  cc1plus (4.0G, user portage) and 1 more, while emerge built app-misc/heavy-1 with 12.0G\n"+
		// Three of the 8 jobs that package.env gives it had room, as large as they were.
		"  Build app-misc/heavy with 3 jobs of make instead of 8:\n"+
		"    /etc/portage/env/jobs3.conf: MAKEOPTS=\"${MAKEOPTS} -j3\"\n"+
		"    /etc/portage/package.env: app-misc/heavy jobs3.conf\n")
	assertLacks(t, got.stdout, light, "other programs")
}

func TestAKillThatTheKernelLogDoesNotTellIsOfTheBuild(t *testing.T) {
	t.Parallel()

	got := killedRun(t, killedFixture(t, "", "", 1, 1), 1)

	assertContains(t, got.stdout, memorySummary+"1 process; lower MAKEOPTS")
	assertContains(t, got.stdout, "\n  processes that the kernel log does not tell, while emerge built "+
		"app-misc/heavy-1\n  Build app-misc/heavy with 4 jobs of make instead of 8:\n")
}

// A program of somebody else that took too much memory made glus blame the package that failed meanwhile, and build
// everything again.
func TestProcessesOfOthersThatRanOutOfMemoryAreNotOfTheBuild(t *testing.T) {
	t.Parallel()

	fix := killedFixture(t, parallelOption, otherKilled(t), 1, 1)
	got := killedRun(t, fix, 1)

	assertContains(t, got.stdout, "\nThe OOM killer killed 1 process of other programs during the builds:\n"+
		"  hog (4.0G, user someone), while emerge built app-misc/heavy-1, app-misc/light-1\n")
	assertLacks(t, got.stdout+got.stderr, "MAKEOPTS", "building again", "Out of memory during")

	if builds := builtAlone(t, fix); len(builds) != 0 {
		t.Errorf("built alone %q", builds)
	}
}

// The kernel kills the largest process, as a virtual machine, though the compilers took more than it together: the
// build goes on, and nothing told it. A package that fails meanwhile fails for another reason, and does not tell which
// of the builds took the memory.
func TestABuildThatHadAServiceKilledIsTold(t *testing.T) {
	t.Parallel()

	victim := strings.NewReplacer("(cc1plus)", "(qemu-system-x86)", "UID:250", "UID:77", "anon-rss:4194304kB",
		"anon-rss:8388608kB").Replace(compilerKilled(t))

	for _, status := range []int{0, 1} {
		got := killedRun(t, killedFixture(t, "", victim, 1, status), status)

		assertContains(t, got.stdout, memorySummary+"1 process; lower MAKEOPTS")
		assertContains(t, got.stdout, "\n  qemu-system-x86 (8.0G, user 77), while emerge built app-misc/heavy-1, "+
			"app-misc/light-1 with 12.0G\n  Build app-misc/heavy with 3 jobs of make instead of 8:\n")
		assertContains(t, got.stdout, "\n  Build app-misc/light with 3 jobs of make instead of 12:\n")

		if status == 0 {
			assertLacks(t, got.stderr, "OOM")
		}
	}
}

// The kernel kills a compiler of light, and glus queue leaves out heavy, which builds beside it: heavy ends because
// glus stopped it, and not for want of memory.
func TestASkippedPackageIsNotToldToRunOutOfMemory(t *testing.T) {
	t.Parallel()

	fix := killedFixture(t, "", compilerKilled(t), 1, 1)
	root := fix.sys.root
	fix.behave(t, emergeFn, listsThree+`echo '>>> Emerging (1 of 2) `+heavy+`::gentoo'
echo '>>> Emerging (2 of 2) `+light+`::gentoo'
cat "`+root+`/records" >>"`+root+kernelLogFile+`"
echo 'oom_kill 4' >"`+root+`/proc/vmstat"
echo '>>> Failed to emerge `+light+`, Log file:'
leave `+heavy+`
build `+heavy+` compile 60 && exit 9
echo '>>> Failed to emerge `+heavy+`, Log file:'
exit 1`)

	got := killedRun(t, fix, 1)
	assertContains(t, got.stdout, "Skipped with glus queue: "+heavy, "Build app-misc/light with ")
	assertLacks(t, got.stdout, "Build app-misc/heavy with ")
}

func TestARebuildThatLeavesOutTheDefaultOptionsIsNotParallelByThem(t *testing.T) {
	t.Parallel()

	fix := killedFixture(t, parallelOption, "", 0, 1)

	for _, test := range []struct {
		options []string
		want    bool
	}{
		{options: nil, want: true},
		{options: []string{"--ignore-default-opts"}, want: false},
		{options: []string{"--ignore-default-opts", "--jobs=2"}, want: true},
	} {
		var command job

		command.sys, command.run = fix.sys, newRunner(os.Stdout, os.Stderr, nil)
		if got := command.buildsInParallel(test.options); got != test.want {
			t.Errorf("%q: %v, want %v", test.options, got, test.want)
		}
	}
}

// testWatch is a watch of the build whose log has the lines that the test writes.
func testWatch(t *testing.T) (*oomWatch, func(string)) {
	t.Helper()

	file, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		closeErr := file.Close()
		if closeErr != nil {
			t.Error(closeErr)
		}
	})

	watch := new(oomWatch)
	watch.job, watch.own, watch.builder = new(job), "/system/glus", portageUID
	watch.job.run = newRunner(os.Stdout, os.Stderr, nil)
	watch.build = watch.job.run.nextBuild()
	watch.job.run.setCurrentLog(file.Name())

	return watch, func(text string) {
		_, writeErr := file.WriteString(text)
		if writeErr != nil {
			t.Fatal(writeErr)
		}
	}
}

func TestThePackagesOfAKillAreThoseBuiltSinceTheLastLook(t *testing.T) {
	t.Parallel()

	watch, write := testWatch(t)

	for _, step := range []struct {
		text string
		want []string
	}{
		{text: ">>> Emerging (1 of 3) " + heavy + "::gentoo\n", want: []string{heavy}},
		{text: "make: >>> Emerging (9 of 9) no/pkg-1\n>>> Emer", want: []string{heavy}},
		{text: "ging (2 of 3) " + light + "::gentoo for /mnt/\n", want: []string{heavy, light}},
		{text: ">>> Installing (1 of 3) " + heavy + "::gentoo\n", want: []string{heavy, light}},
		{text: ">>> Completed (1 of 3) " + heavy + "::gentoo\n", want: []string{heavy, light}},
		{text: ">>> Emerging binary (3 of 3) app-misc/ready-1::gentoo\n", want: []string{light}},
		{text: ">>> Failed to emerge " + light + ", Log file:\n", want: []string{light}},
		{text: "", want: nil},
	} {
		write(step.text)

		if got := watch.build.follow(); !slices.Equal(got, step.want) {
			t.Errorf("after %q: %q, want %q", step.text, got, step.want)
		}
	}

	told := watch.build.told
	if !slices.Equal(told.completed, []string{heavy}) || !slices.Equal(told.failed, []string{light}) {
		t.Errorf("completed %q, failed %q", told.completed, told.failed)
	}

	err := watch.build.Close()
	if err != nil {
		t.Error(err)
	}
}

func TestAKillIsOfTheBuildByItsAccountAndCgroup(t *testing.T) {
	t.Parallel()

	const root = "3,1,1,-;Memory cgroup out of memory: Killed process 9 (install) total-vm:9kB, anon-rss:4kB, " +
		"file-rss:2kB, shmem-rss:1kB, UID:0 pgtables:1kB oom_score_adj:0"

	task := func(cgroup string) string {
		return "6,1,1,-;oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=/,mems_allowed=0,global_oom," +
			"task_memcg=" + cgroup + ",task=install,pid=9,uid=0"
	}

	for name, test := range map[string]struct {
		lines   []string
		size    int64
		uid     int64
		ofBuild bool
	}{
		"root, of the run": {lines: []string{task("/system/glus"), root}, size: 7 << 10, uid: 0, ofBuild: true},
		"root, below it":   {lines: []string{task("/system/glus/a,b"), root}, size: 7 << 10, uid: 0, ofBuild: true},
		"root, a service":  {lines: []string{task("/system/glusterd"), root}, size: 7 << 10, uid: 0, ofBuild: false},
		"root, a cgroup of Portage": {
			lines: []string{task("/portage/emerge-7/app-misc_heavy-1"), root}, size: 7 << 10, uid: 0, ofBuild: true,
		},
		"Linux 5.0": {
			lines: []string{"3,1,1,-;Killed process 9 (cc1) total-vm:9kB, anon-rss:4kB, file-rss:0kB, shmem-rss:0kB"},
			size:  4 << 10, uid: -1, ofBuild: true,
		},
		"Linux 5.3": {
			lines: []string{"3,1,1,-;Out of memory: Killed process 9, UID 1000, (hog) total-vm:9kB, anon-rss:4kB, " +
				"file-rss:0kB, shmem-rss:0kB"},
			size: 4 << 10, uid: 1000, ofBuild: false,
		},
		// Those of a user namespace go up to the last UID, which an int of 32 bits does not hold.
		"the last UID": {
			lines: []string{"3,1,1,-;Out of memory: Killed process 9 (hog) total-vm:9kB, anon-rss:4kB, file-rss:0kB, " +
				"shmem-rss:0kB, UID:4294967294 pgtables:1kB oom_score_adj:0"},
			size: 4 << 10, uid: math.MaxUint32 - 1, ofBuild: false,
		},
	} {
		watch, _ := testWatch(t)
		for _, line := range test.lines {
			watch.record(line + "\n")
		}

		if len(watch.kills) != 1 {
			t.Errorf("%s: %+v", name, watch.kills)

			continue
		}

		kill := watch.kills[0]
		if kill.size != test.size || kill.uid != test.uid || kill.ofBuild != test.ofBuild {
			t.Errorf("%s: %+v", name, kill)
		}
	}

	// A program can write to the log too, but not as the kernel.
	watch, _ := testWatch(t)
	watch.record("12" + strings.TrimPrefix(root, "3"))

	if len(watch.kills) != 0 {
		t.Errorf("a program told %+v", watch.kills)
	}
}

// With cgroups v1, OpenRC leaves the services in the root cgroup of the memory, and each container has one of its own.
func TestAContainerIsNotOfTheBuildInTheRootCgroup(t *testing.T) {
	t.Parallel()

	for cgroup, want := range map[string]bool{"/": true, "/docker/f00": false} {
		watch, _ := testWatch(t)
		watch.own = "/"

		for _, line := range []string{
			"6,1,1,-;oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=/,mems_allowed=0,oom_memcg=" + cgroup +
				",task_memcg=" + cgroup + ",task=java,pid=9,uid=0",
			"3,1,1,-;Memory cgroup out of memory: Killed process 9 (java) total-vm:9kB, anon-rss:4kB, file-rss:2kB, " +
				"shmem-rss:1kB, UID:0 pgtables:1kB oom_score_adj:0",
		} {
			watch.record(line + "\n")
		}

		if len(watch.kills) != 1 || watch.kills[0].ofBuild != want {
			t.Errorf("%s: %+v", cgroup, watch.kills)
		}
	}
}

func TestTheCgroupOfTheRunIsTheOneOfItsMemory(t *testing.T) {
	t.Parallel()

	for content, want := range map[string]string{
		"0::/system/glus\n":                       "/system/glus",
		"11:cpu,cpuacct:/a\n9:memory:/b\n0::/c\n": "/b",
		"9:memory:/b\n0::/c\n1:name=systemd:/d\n": "/b",
		"": "/",
	} {
		var command job

		command.sys = new(system)
		command.sys.root = t.TempDir()

		err := os.MkdirAll(command.sys.proc("self"), 0o700)
		if err == nil {
			err = os.WriteFile(command.sys.proc("self", "cgroup"), []byte(content), 0o600)
		}

		if err != nil {
			t.Fatal(err)
		}

		if got := command.ownCgroup(); got != want {
			t.Errorf("%q: %q, want %q", content, got, want)
		}
	}
}

func TestFewerJobsAreThoseThatTheMemoryHadRoomFor(t *testing.T) {
	t.Parallel()

	const gibibyte = 1 << 30

	for _, test := range []struct {
		held, largest int64
		jobs, want    int
	}{
		{held: 0, largest: 0, jobs: 12, want: 6},
		{held: 0, largest: 0, jobs: 2, want: 1},
		{held: 0, largest: 0, jobs: 1, want: 1},
		{held: 50 * gibibyte, largest: 5 * gibibyte, jobs: 12, want: 6},
		{held: 50 * gibibyte, largest: 20 * gibibyte, jobs: 12, want: 2},
		{held: gibibyte, largest: gibibyte, jobs: 12, want: 1},
	} {
		var kill oomKill

		kill.held, kill.largest = test.held, test.largest
		if got := kill.fewerJobs(test.jobs); got != test.want {
			t.Errorf("%+v: %d", test, got)
		}
	}
}

// The watch looks while the build runs: a package that ended long before is not one that ran out of memory.
func TestTheWatchLooksDuringTheBuild(t *testing.T) {
	t.Parallel()

	fix := killedFixture(t, "", compilerKilled(t), 1, 1)
	fix.behave(t, emergeFn, `case " $* " in
*" -f "*) ;;
*" -- app-misc/heavy app-misc/light "*)
	echo ">>> Emerging (1 of 2) `+light+`::gentoo"
	echo ">>> Completed (1 of 2) `+light+`::gentoo"
	echo ">>> Emerging (2 of 2) `+heavy+`::gentoo"
	sleep `+strconv.FormatFloat((oomInterval+oomInterval/4).Seconds(), 'f', 1, 64)+`
	cat "`+fix.sys.root+`/records" >>"`+fix.sys.root+kernelLogFile+`"
	echo "oom_kill 4" >"`+fix.sys.root+`/proc/vmstat" ;;
esac`)

	started := time.Now()
	got := killedRun(t, fix, 0)

	assertContains(t, got.stdout, "while emerge built app-misc/heavy-1 with 12.0G\n")

	if time.Since(started) < oomInterval {
		t.Error("the build did not last")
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
