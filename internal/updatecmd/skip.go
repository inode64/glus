package updatecmd

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/stale"
)

const (
	// skipSuffix ends the name of the file, beside the log of a build, that has the versions that glus queue leaves
	// out of it. A build without the file cannot leave out any.
	skipSuffix = ".skip"
	// skipInterval is how often a build looks at that file: a package may take less than a second to build.
	skipInterval = 100 * time.Millisecond
	// skipGrace is how long the processes of a build that is stopped have to end by themselves.
	skipGrace = 10 * time.Second
	// buildFailed is the exit status of an emerge that did not merge every package.
	buildFailed = 1
)

// buildPhase is the command line of a process that builds a package, in the phases before its files reach the
// system: a merge is never stopped. Portage puts the package before the sandbox, as in "[cat/pkg-1] sandbox
// /usr/lib/portage/python3.14/ebuild.sh compile". Without the sandbox, bash runs ebuild.sh in its own place.
var buildPhase = regexp.MustCompile(
	`^(?:\[(\S+)\] .*|\S*bash \S*)/ebuild\.sh (?:unpack|prepare|configure|compile|test|install)$`,
)

// skipWatch stops the builds of the packages that glus queue leaves out while emerge runs, as it reaches them. emerge
// takes them for packages that failed, and goes on with those that do not need them.
type skipWatch struct {
	run        *runner
	build      *buildOutput
	quit, done chan struct{}
	// stopping are the processes that were told to end, by their number.
	stopping map[int]stoppingProcess
	// file is where glus queue writes the versions to skip, wanted; stopped are those whose build was stopped.
	file            string
	wanted, stopped []string
	grace           time.Duration
}

// stoppingProcess is a process that was told to end at since.
type stoppingProcess struct {
	since   time.Time
	process *os.Process
}

// buildSkipping runs args, an emerge that builds, without the packages that glus queue leaves out meanwhile, or left
// out of a build before. They do not fail the build, nor do those that emerge does not build because they need one.
func (j *job) buildSkipping(args []string) int {
	if j.set.pretend == yes || j.set.debug == yes || j.run.dryRun {
		return j.run.pretendCommand(args)
	}

	watch := j.watchSkips()
	status := j.run.pretendCommand(args)

	close(watch.quit)
	<-watch.done

	err := watch.build.Close()
	if err != nil {
		j.run.warn(err.Error())
	}

	return j.skipOutcome(watch, status)
}

// watchSkips looks at the next command of the run, an emerge, until quit closes.
func (j *job) watchSkips() *skipWatch {
	watch := &skipWatch{
		run: j.run, build: j.run.nextBuild(), quit: make(chan struct{}), done: make(chan struct{}),
		stopping: map[int]stoppingProcess{}, file: "", wanted: j.skips, stopped: nil, grace: skipGrace,
	}

	go repeat(skipInterval, watch.quit, watch.done, watch.look)

	return watch
}

// look stops the builds of the packages to skip that emerge began.
func (w *skipWatch) look() {
	w.build.follow()

	if w.build.output == nil || !w.readFile() {
		return
	}

	for _, name := range w.wanted {
		if slices.Contains(w.build.told.building, name) && w.stop(name) {
			w.stopped = appendNew(w.stopped, []string{name})
		}
	}

	w.killLate()
}

// readFile reads the versions to skip, and tells whether it could. The first time, it writes those left out of a
// build before.
func (w *skipWatch) readFile() bool {
	if w.file == "" {
		w.file = w.build.log + skipSuffix

		err := writeSkips(w.file, w.wanted)
		if err != nil {
			w.run.warn("glus queue cannot skip packages of this build: " + err.Error())
		}
	}

	wanted, err := readSkips(w.file)
	if err != nil {
		return false
	}

	w.wanted = wanted

	return true
}

// stop tells the processes that build name to end, and reports whether there is any.
func (w *skipWatch) stop(name string) bool {
	var held []*os.Process

	// They are held until all are found: one that a process started meanwhile would go on alone after its end.
	for {
		found := w.hold(name)
		if len(found) == 0 {
			break
		}

		held = append(held, found...)
	}

	for _, process := range held {
		for _, signal := range []os.Signal{syscall.SIGTERM, syscall.SIGCONT} {
			err := process.Signal(signal)
			if err != nil && !errors.Is(err, os.ErrProcessDone) {
				w.run.warn("Unable to stop a build: " + err.Error())
			}
		}
	}

	return len(held) > 0
}

// hold stops for now the processes that build name, but those that were told to end, and returns them.
func (w *skipWatch) hold(name string) []*os.Process {
	var held []*os.Process

	for _, pid := range buildProcesses(w.run.activeProcess(), name) {
		if _, told := w.stopping[pid]; told {
			continue
		}

		process, err := os.FindProcess(pid)
		if err == nil {
			err = process.Signal(syscall.SIGSTOP)
		}

		// One that ended meanwhile started its last process.
		if err == nil {
			w.stopping[pid] = stoppingProcess{since: time.Now(), process: process}
			held = append(held, process)
		}
	}

	return held
}

// killLate kills the processes that did not end in time.
func (w *skipWatch) killLate() {
	for pid, told := range w.stopping {
		if time.Since(told.since) < w.grace {
			continue
		}

		err := told.process.Kill()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			w.run.warn("Unable to stop a build: " + err.Error())
		}

		delete(w.stopping, pid)
	}
}

// buildProcesses are the processes below top, an emerge, that build the package name, and those that they started.
func buildProcesses(top int, name string) []int {
	pids, err := stale.PIDs(procDir)
	if err != nil || top == 0 {
		return nil
	}

	children := map[int][]int{}

	for _, pid := range pids {
		above := parent(pid)
		children[above] = append(children[above], pid)
	}

	var building []int

	for _, pid := range descendants(children, top) {
		if buildsPackage(pid, name) {
			building = appendNew(building, append([]int{pid}, descendants(children, pid)...))
		}
	}

	return building
}

// descendants are the processes that pid started, and those that they did.
func descendants(children map[int][]int, pid int) []int {
	found := slices.Clone(children[pid])
	for index := 0; index < len(found); index++ {
		found = append(found, children[found[index]]...)
	}

	return found
}

// buildsPackage tells whether process pid runs a phase of the build of the package name.
func buildsPackage(pid int, name string) bool {
	content, err := os.ReadFile(processFile(pid, "cmdline"))
	if err != nil {
		return false
	}

	phase := buildPhase.FindStringSubmatch(strings.TrimSpace(strings.ReplaceAll(string(content), "\x00", " ")))
	if len(phase) == 0 {
		return false
	}

	if phase[1] != "" {
		return phase[1] == name
	}

	content, err = os.ReadFile(processFile(pid, "environ"))

	return err == nil && slices.ContainsFunc(strings.Split(string(content), "\x00"), func(variable string) bool {
		return strings.HasPrefix(variable, "PORTAGE_BUILDDIR=") && strings.HasSuffix(variable, "/"+name)
	})
}

// readSkips are the versions of the file name, a line each.
func readSkips(name string) ([]string, error) {
	content, err := os.ReadFile(name) //nolint:gosec // A file of the run logs.
	if err != nil {
		return nil, fmt.Errorf("read the packages to skip: %w", err)
	}

	return strings.Fields(string(content)), nil
}

// writeSkips writes versions to the file name.
func writeSkips(name string, versions []string) error {
	text := ""
	if len(versions) > 0 {
		text = strings.Join(versions, "\n") + "\n"
	}

	return atomicfile.Replace(name, []byte(text))
}

// skipOutcome notes what watch left out of the build that ended with status, and returns the status of the rest.
func (j *job) skipOutcome(watch *skipWatch, status int) int {
	merged := func(name string) bool { return slices.Contains(watch.build.told.completed, name) }

	// A package that was skipped may be taken back for a later build, where it, or one that needs it, may fail.
	built := func(name string) bool {
		return merged(name) || slices.Contains(watch.build.told.failed, name) && !slices.Contains(watch.stopped, name)
	}

	j.skips = watch.wanted
	j.leftOut, j.unbuilt = slices.DeleteFunc(j.leftOut, built), slices.DeleteFunc(j.unbuilt, built)

	late := slices.DeleteFunc(slices.Clone(watch.wanted), func(name string) bool { return !merged(name) })
	if len(late) > 0 {
		j.run.warn("Merged before it could be skipped: " + strings.Join(late, ", "))
	}

	skipped := slices.DeleteFunc(watch.stopped, merged)
	if len(skipped) == 0 {
		return status
	}

	j.leftOut = appendNew(j.leftOut, skipped)

	if status != buildFailed {
		return status
	}

	dropped, whole, err := j.onlySkipped(skipped, watch.build.told.completed)
	if err != nil {
		j.run.warn("Unable to tell whether anything else failed: " + err.Error())
	}

	if err != nil || !whole {
		return status
	}

	j.unbuilt = appendNew(j.unbuilt, dropped)

	for _, line := range j.skipSummary() {
		j.run.info(line)
	}

	return 0
}

// onlySkipped tells the packages that the last emerge did not build because they need one that failed, and whether
// all that it did not merge are those and skipped: that nothing else failed or was left.
func (j *job) onlySkipped(skipped, completed []string) ([]string, bool, error) {
	command := j.lastCommand()
	found, readErr := readFailures(command)
	queue, listErr := readQueue(j.sys, command)

	err := errors.Join(readErr, listErr)
	if err != nil {
		return nil, false, err
	}

	var dropped []string

	for index := range found {
		switch {
		case found[index].cause == notBuilt:
			dropped = append(dropped, found[index].pkg)
		case !slices.Contains(skipped, found[index].pkg):
			return dropped, false, nil
		}
	}

	// Without a list, as with --quiet in EMERGE_DEFAULT_OPTS, emerge may have left any package.
	if len(queue) == 0 {
		return dropped, false, nil
	}

	left := concat(skipped, dropped)

	for _, merge := range queue {
		if !slices.Contains(left, merge.Package) && !slices.Contains(completed, merge.Package) {
			return dropped, false, nil
		}
	}

	return dropped, true, nil
}

// skipSummary tells the packages that glus queue left out of the run, and those that were not built without them.
func (j *job) skipSummary() []string {
	var lines []string

	if len(j.leftOut) > 0 {
		lines = append(lines, "Skipped with glus queue: "+strings.Join(j.leftOut, ", "))
	}

	if len(j.unbuilt) > 0 {
		lines = append(lines, "Not built, as they need a skipped package: "+strings.Join(j.unbuilt, ", "))
	}

	return lines
}
