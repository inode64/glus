package updatecmd

import (
	"bytes"
	"cmp"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/healthchecks"
)

const (
	// Portage exits with 2 for wrong arguments; with 126 and 127 the shell could not run it.
	badArguments = 2
	// How a step ended, in steps.tsv and the summary.
	stepCompleted = "completed"
	stepSkipped   = "skipped"
	stepFailed    = "failed"
	// stepInterrupted is the state of what a signal stopped.
	stepInterrupted = "interrupted"
	// Programs that several steps run.
	emergeProgram     = "emerge"
	emaintProgram     = "emaint"
	eselectProgram    = "eselect"
	mountpointProgram = "mountpoint"
	systemctlProgram  = "systemctl"
	envProgram        = "env"
	secondsPerHour    = 3600
	secondsPerMin     = 60
)

// badInvocation is what emerge writes when retrying cannot help.
var badInvocation = regexp.MustCompile(
	`Invalid atom|is not a valid package atom|unrecognized arguments:|no such option:`,
)

// atomWarning is what Portage writes for an atom of a file of /etc/portage that it leaves out, and goes on.
var atomWarning = regexp.MustCompile(`(?m)^--- Invalid atom in .*$`)

// step is a step of the plan: a title and what it runs, which returns an exit status. The failure of a step stops
// the run, unless it goes on: then the run fails at its end.
type step struct {
	run    func() int
	title  string
	goesOn bool
	// always runs the step after a failure has stopped the run: it configures what the run merged before that.
	always bool
}

// stepRecord is a line of steps.tsv, kept for the summary.
type stepRecord struct {
	state   string
	title   string
	index   int
	status  int
	seconds int
}

// job is the state of a run, as glus.sh kept it in shell variables: the settings, the arguments that its emerge
// commands share, its plan and what it mounted.
type job struct {
	started       time.Time
	activeStarted time.Time
	run           *runner
	set           *settings
	sys           *system
	lock          *os.File
	// check is the Healthchecks check that the run reports to, once it started.
	check *healthchecks.Check
	// newsBefore are the unread news when the run started.
	newsBefore map[string]string
	syncWord   string
	skipped    string
	syncSkip   string
	plan       []step
	records    []stepRecord
	// baseArgs are the first options of every emerge.
	baseArgs    []string
	excludeArgs []string
	emergeOpts  []string
	binaryArgs  []string
	pretendArgs []string
	emaintArgs  []string
	packageArgs []string
	// skips are the versions that glus queue leaves out of the builds, leftOut those that they skipped for it, and
	// unbuilt those that emerge did not build because they need one.
	skips, leftOut, unbuilt []string
	// theirs are the packages that the clients have installed, once clientsRead.
	theirs []string
	// clientsFailed are the clients with errors, and clientsLeft those not updated after a broken one.
	clientsFailed, clientsLeft []string
	// elogPath is Portage's summary.log, which was elogFile and ended at elogOffset when the run started.
	elogPath string
	elogFile fs.FileInfo
	// notes end the summary: why the commands failed, the warnings and errors of the packages, the news, and what
	// runs the old code.
	notes   []string
	mounted []string
	// clientMounts are what a signal left mounted on the clients.
	clientMounts []clientMount
	// cutMount is the tree whose mount a signal stopped, which may be mounted all the same, or nil.
	cutMount      *clientMount
	unmountFailed []string
	// oomKilled are the processes that the OOM killer killed during the builds.
	oomKilled []oomKill
	// retriedLogs are the logs of the commands that failed and ran again.
	retriedLogs []string
	elogOffset  int64
	active      int
	// oomRetried tells that a build ran again after the OOM killer killed its processes.
	oomRetried  bool
	clientsRead bool
	// signalled tells that a signal to glus stopped the run.
	signalled bool
}

// buildPlan lists the steps of the run, as glus.sh's build_plan did; the commands besides update run some of
// them.
func (j *job) buildPlan() {
	set := j.set
	j.plan = nil

	switch set.command {
	case syncCommand:
		j.planSync()

		return
	case cleanCommand:
		j.planClean()

		return
	case maintainCommand:
		j.planBeforeCompile()
		j.planMaintenance()

		return
	case clientsCommand:
		j.add("Update clients", j.updateClients)

		return
	}

	if set.compiler != "" {
		j.add("Rebuild compiler: "+set.compiler, j.rebuildCompiler)

		return
	}

	if set.rebuild {
		j.add("Rebuild categories: "+strings.Join(fields(set.categories), " "), j.rebuildCategories)

		return
	}

	if set.packagesOnly {
		j.add("Update selected packages: "+set.packages, func() int {
			return j.compile(append([]string{"-u", "--"}, j.packageArgs...)...)
		})

		return
	}

	j.planSync()
	j.planBeforeCompile()
	j.add("Update portage", func() int { return j.compile("-u", "portage") })
	j.add("Check crypt headers", j.ensureCrypt)

	if set.system == yes {
		j.add("Update system", j.updateSystem)
	}

	j.planSets()

	if set.fetch != yes {
		j.planMaintenance()
	}
}

// planBeforeCompile prepares the builds: the hook, and the configuration that Portage reads.
func (j *job) planBeforeCompile() {
	if j.set.pretend != yes && j.set.fetch != yes {
		j.addHook("Before compile hook", beforeCompile)
		j.add("Portage build directories", j.cleanPortageDir)
		j.add("Merge Portage configuration", j.etcUpdatePortage)
		j.addSpaceCheck()
	}
}

// disabledOrPretend is why a step that the settings or pretend mode leave out does not run.
const disabledOrPretend = "Disabled or pretend mode"

func (j *job) planSync() {
	const step = "Sync portage"

	switch {
	case j.syncWord == yes && j.set.pretend != yes:
		j.addSync(step, j.syncPortage)
	case j.syncSkip != "" && j.set.pretend != yes:
		j.add(step, func() int { return j.skip(j.syncSkip) })
	default:
		j.add(step, func() int { return j.skip(disabledOrPretend) })
	}
}

// addSync adds the step that syncs the repositories or the package lists, between the sync hooks.
func (j *job) addSync(step string, run func() int) {
	j.addHook("Before sync hook", beforeSync)
	j.add(step, run)
	j.addHook("After sync hook", afterSync)
}

func (j *job) planSets() {
	set := j.set

	switch {
	case set.world == yes:
		j.add("Update world", j.updateWorld)
	case set.full == yes:
		j.add("Rebuild world", func() int {
			return j.compile("-ueDN", "world", "--complete-graph=y", set.bdepsOption())
		})
	default:
		if set.live == yes {
			j.add("Update live packages", func() int { return j.compile("@live-rebuild") })
		}

		sets := slices.Clone(j.packageArgs)
		args := []string{"-u"}

		if set.security == yes {
			sets = append(sets, "@security")
		}

		if set.golang == yes {
			sets = append(sets, "@golang-rebuild")
			// With --update alone Portage keeps current Go applications without examining their compiler.
			args = append(args, deepOption, set.bdepsOption())
		}

		switch {
		case len(sets) > 0:
			j.add("Update sets", func() int { return j.compile(concat(args, sets)...) })
		case set.modules != yes:
			j.add("Optional package sets", func() int { return j.skip("No package sets selected") })
		}

		if set.modules == yes {
			j.add("Rebuild kernel modules", j.rebuildModules)
		}
	}
}

func (j *job) planMaintenance() {
	set := j.set

	// Before the clean, which removes the versions that an upgrade goes through, such as an intermediate major
	// version of Nextcloud. A copy that waits for one must not keep the system from being maintained: the step
	// goes on, and fails the run at its end. It runs after an update that failed too: the packages merged before
	// the failure need their configuration, and glus webapps configures only those whose version changed.
	if set.webapps == yes {
		j.plan = append(j.plan, step{
			run: j.updateWebapps, title: "Update web applications", goesOn: true, always: true,
		})
	}

	if set.clean == yes {
		j.addDepclean()
	}

	j.add("Rebuild preserved packages", func() int { return j.emergeAction("@preserved-rebuild") })

	if len(j.libraryCheckers()) > 0 {
		j.add("Rebuild packages built against older libraries", j.rebuildAgainstLibraries)
	}

	// A pretend run shows what these two would build, with their --pretend: a Perl that cannot be updated fails the
	// run there as it would fail the real one.
	j.add("Update Perl packages", j.rebuildPerl)

	if set.check == yes {
		j.add("Check reverse dependencies", j.rebuildDependencies)

		if set.qcheck == yes && set.pretend != yes {
			j.add("Check package integrity", j.checkIntegrity)
		}
	}

	if set.pretend != yes {
		j.addHook("After compile hook", afterCompile)
	}

	j.add("Maintain world metadata", j.maintainWorld)

	if set.clean == yes {
		j.addArchiveCleaning()
	}

	// Once this system is up to date, checked and clean, as the hook that updated them was. A pretend run does
	// not reach them, as it did not run that hook.
	if set.command == updateCommand && set.pretend != yes && len(fields(set.clients)) > 0 {
		j.add("Update clients", j.updateClients)
	}

	// systemd may have been merged before a step that failed.
	j.plan = append(j.plan, step{run: j.changeVersions, title: "Check systemd version", goesOn: false, always: true})
}

// maintainWorld checks or repairs the world set with glus world. Selections that it retains for review, as those of
// packages whose ebuilds are gone, are a note and not a failure of the run, as they were not for emaint world:
// glus doctor tells of them too.
func (j *job) maintainWorld() int {
	args := concat([]string{j.sys.glus, "world"}, j.emaintArgs)
	retained := false

	// command also returns 1 when it cannot run glus world: only the status of the program tells of selections.
	status := j.run.command(commandFlags{pretendSafe: true, discard: false}, args, func(out io.Writer) int {
		status := j.run.exec(args, nil, out, out)
		if retained = status == cli.ExitFound; retained {
			return 0
		}

		return status
	})
	if retained {
		j.run.warn("glus world retains selections for review: glus world --check lists them")
	}

	return status
}

// planClean is the plan of glus clean: the packages that it names, then those that nothing needs, and the archives.
func (j *job) planClean() {
	if len(j.set.removals) > 0 {
		j.add("Remove the named packages", j.removeNamed)
	}

	j.addDepclean()
	j.addArchiveCleaning()
}

func (j *job) addDepclean() {
	j.add("Remove unused packages", j.removeUnusedHere)
}

// addArchiveCleaning removes the archives that no installed version needs: the binary packages only where the
// run uses them, or where clients install them, since a host that builds them for others keeps them else.
func (j *job) addArchiveCleaning() {
	if len(j.binaryArgs) > 0 || len(fields(j.set.clients)) > 0 {
		j.add("Clean binary archives", j.cleanBinaries)
	}

	j.add("Clean source archives", func() int { return j.eclean("distfiles") })
}

func (j *job) add(title string, run func() int) {
	j.plan = append(j.plan, step{run: run, title: title, goesOn: false, always: false})
}

// checkIntegrity checks the files of the installed packages with glus qcheck.
func (j *job) checkIntegrity() int {
	return j.run.command(commandFlags{}, []string{j.sys.glus, "qcheck"}, nil)
}

// updateWebapps runs glus webapps, which only tells what it would do when the run pretends. The check of this run
// covers it: that of glus webapps would take it for a run of its own.
func (j *job) updateWebapps() int {
	args := []string{j.sys.glus, "webapps", "--no-healthchecks"}
	if j.set.pretend == yes {
		args = append(args, "--pretend")
	}

	return j.run.pretendCommand(args)
}

// addHook adds the step of a hook that glus.yml sets.
func (j *job) addHook(title, name string) {
	value := j.set.vars[name]
	if value == "" {
		return
	}

	j.add(title, func() int { return j.runHook(name) })
}

// runHook runs the hook of glus.yml name, when it is set.
func (j *job) runHook(name string) int {
	args, err := splitHook(j.set.vars[name])
	if err != nil {
		j.run.error(invalid(name, err.Error()))

		return refused
	}

	if len(args) == 0 {
		return 0
	}

	return j.run.command(commandFlags{}, args, nil)
}

// execute runs the plan, as glus.sh's execute_plan did: a failed step stops it, and the rest are skipped but those
// that always run. The status is that of the step that stopped the run, or of the first that failed and went on.
func (j *job) execute() int {
	failed, stopped := 0, 0

	for index, current := range j.plan {
		if stopped != 0 && !current.always {
			j.skipStep(index, "previous step failed")

			continue
		}

		j.skipped = ""
		j.run.step = strconv.Itoa(index)
		started := time.Now()
		j.active, j.activeStarted = index, started

		if j.run.dryRun {
			j.run.info("Plan step: " + current.title)
		} else {
			j.run.info(current.title)
		}

		status := current.run()
		if j.run.isStopped() {
			return status
		}

		seconds := int(time.Since(started).Seconds())

		if !j.run.dryRun {
			j.run.info(processTime(seconds))
		}

		j.recordStep(index, status, seconds, current.title)
		j.active = -1

		switch {
		case status == 0:
		case current.goesOn:
			failed = cmp.Or(failed, status)
		default:
			stopped = cmp.Or(stopped, status)
		}
	}

	return cmp.Or(stopped, failed)
}

// skipFrom records the steps from first on as skipped, and why.
func (j *job) skipFrom(first int, why string) {
	for next := first; next < len(j.plan); next++ {
		j.skipStep(next, why)
	}
}

// skipStep records the step at index as skipped, and why.
func (j *job) skipStep(index int, why string) {
	j.record(stepRecord{
		state: stepSkipped, title: j.plan[index].title + " (" + why + ")", index: index, status: 0, seconds: 0,
	})
}

func (j *job) recordStep(index, status, seconds int, title string) {
	state := stepCompleted

	switch {
	case status != 0:
		state = stepFailed
	case j.skipped != "":
		state = stepSkipped
	}

	if j.skipped != "" {
		title += " (" + j.skipped + ")"
	}

	j.record(stepRecord{state: state, title: title, index: index, status: status, seconds: seconds})
}

// record keeps a step's result for the summary and in steps.tsv.
func (j *job) record(result stepRecord) {
	j.records = append(j.records, result)
	j.run.appendLog(stepsFile, strconv.Itoa(result.index)+"\t"+result.state+"\t"+strconv.Itoa(result.status)+"\t"+
		strconv.Itoa(result.seconds)+"\t"+result.title+"\n", "step")
}

// skip marks the current step as skipped, and why.
func (j *job) skip(reason string) int {
	j.skipped = reason
	j.run.info("Skipped: " + reason)

	return 0
}

// cleanPortageDir leaves the build directories to Portage: a process check cannot protect against a build that
// starts while they are removed, and Portage locks them itself.
func (j *job) cleanPortageDir() int {
	j.skipped = "Build directories are managed by Portage"
	j.run.info(j.skipped)

	return 0
}

// etcUpdatePortage merges the pending updates of /etc/portage, which the builders of binary packages manage.
func (j *job) etcUpdatePortage() int {
	if j.set.fetch == yes || j.set.pretend == yes && j.set.debug != yes {
		return 0
	}

	return j.run.command(commandFlags{pretendSafe: false, discard: true},
		[]string{j.sys.etcUpdate, "--automode", "-5", "/etc/portage"}, nil)
}

// compile downloads, then builds, what emerge gets args for, as glus.sh's compile did. Outside a targeted run it
// refreshes the toolchain before and after, and repairs broken merges.
func (j *job) compile(args ...string) int {
	set := j.set
	discard := commandFlags{pretendSafe: false, discard: true}

	if !set.selective() {
		status := j.run.command(discard, []string{"update_devel"}, j.updateDevel)
		if status != 0 {
			return status
		}
	}

	emerge, found := j.findEmerge()
	if !found {
		return refused
	}

	status := j.chooseBuilds(emerge, args)
	if status != 0 {
		return status
	}

	flags := concat([]string{"--keep-going", "--fail-clean", "y"}, j.emergeArgs())
	options := concat(flags, args)

	if set.pretend != yes {
		status = j.fetch(emerge, options, args)
		if status != 0 {
			return status
		}
	}

	if set.fetch != no {
		return 0
	}

	// The extra options go before args, which may end with "--" and the packages.
	build := func(extra ...string) int {
		return j.buildSkipping(concat([]string{emerge, "-v", "-1"}, flags, extra, args))
	}

	status = j.buildWatchingOOM(options, build)
	if status != 0 || set.selective() {
		return status
	}

	status = j.run.pretendCommand(concat([]string{emaintProgram}, j.emaintArgs, []string{"--yes", "merges"}))
	if status != 0 {
		return status
	}

	return j.run.command(discard, []string{"update_devel"}, j.updateDevel)
}

// fetch downloads what the build needs, trying again after a failure that may pass.
func (j *job) fetch(emerge string, options, args []string) int {
	status := j.retried(commandFlags{}, "Fetch", j.retryable, concat([]string{emerge, "-f", "-1"}, options), nil)

	// A run stopped while it waits to try again tells so itself.
	if status != 0 && !j.run.isStopped() {
		j.run.error("Failed to fetch packages: " + formatCommand(args))
	}

	return status
}

// retryable tells whether a failed download may pass another time: Portage exits with 1 for transient download
// errors and for several other causes, but never for wrong arguments or signals.
func (j *job) retryable(status int) bool {
	if status == badArguments || !transient(status) {
		return false
	}

	content, err := os.ReadFile(j.run.lastLog)
	if err != nil {
		return true
	}

	return !badInvocation.Match(atomWarning.ReplaceAll(content, nil))
}

// logRetry records in retries.log that the last command, which failed, runs again.
func (j *job) logRetry(text string) {
	j.retriedLogs = append(j.retriedLogs, j.run.currentLog())
	j.run.appendLog("retries.log", text, "retry")
}

// syncPortage syncs the repositories, once more after a failure: a mirror that fails the Manifest verification
// aborts the sync, and the next one picks another.
func (j *job) syncPortage() int {
	sync := []string{emaintProgram, "-a", "sync"}

	status := j.run.command(commandFlags{}, sync, nil)
	if status == 0 || j.run.dryRun || j.set.debug == yes {
		return status
	}

	if status != badArguments && transient(status) {
		j.run.warn("Sync failed; retrying once")
		j.logRetry("Sync retry after exit " + strconv.Itoa(status) + "\n")

		status = j.run.command(commandFlags{}, sync, nil)
	}

	return status
}

// updateDevel selects the newest binutils and GCC and the Python of python-exec, as glus.sh's update_devel did,
// with its output to out. The environment follows /etc/profile after each selection, so that the builds use the
// new toolchain.
func (j *job) updateDevel(out io.Writer) int {
	set := j.set
	if set.fetch == yes || set.pretend == yes || set.debug == yes {
		return 0
	}

	actions := []func() int{func() int { return j.runTo(out, "etc-update", "-p") }}

	for _, tool := range []string{j.sys.binutilsConfig, j.sys.gccConfig} {
		actions = append(actions,
			func() int { return j.runTo(out, tool, "latest") },
			func() int { return j.runTo(out, j.sys.envUpdate) },
			func() int { return j.reloadProfile(out) },
		)
	}

	search := searchPath(j.run.env)
	_, err := lookPath(eselectProgram, search)

	merge := func() int { return j.runTo(out, "etc-update", "--automode", "-5", "/etc/python-exec") }

	// The selector runs before and after the merge of python-exec's configuration: the new Python may only exist
	// after it.
	if err == nil && j.run.quietly(eselectProgram, "modules", "has", "python") {
		update := func() int { return j.runTo(out, eselectProgram, "python", "update", "--python3") }
		actions = append(actions, update, merge, update)
	} else {
		actions = append(actions, func() int {
			j.run.infoTo(out, "Skipping Python selector update: eselect python is not installed")

			return 0
		}, merge)
	}

	for _, action := range actions {
		status := action()
		if status != 0 {
			return status
		}
	}

	return 0
}

// runTo runs program with args, with their output to out.
func (j *job) runTo(out io.Writer, program string, args ...string) int {
	return j.run.exec(concat([]string{program}, args), nil, out, out)
}

// reloadProfile takes the environment that /etc/profile leaves, as glus.sh's ". /etc/profile" did.
func (j *job) reloadProfile(out io.Writer) int {
	var env bytes.Buffer

	// The profile's own output goes with the command's, apart from the environment.
	status := j.run.exec([]string{"bash", "-c", `. "$1" >&2 && env -0`, "bash", j.sys.profile}, nil, &env, out)
	if status != 0 {
		return status
	}

	// The shell that read the profile sets these for itself, as it likes: the run keeps its own.
	shellOwn := func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")

		return key == "_" || key == "SHLVL"
	}
	values := strings.Split(strings.TrimSuffix(env.String(), "\x00"), "\x00")
	own := slices.DeleteFunc(slices.Clone(j.run.env), func(entry string) bool { return !shellOwn(entry) })
	j.run.env = append(slices.DeleteFunc(values, shellOwn), own...)

	return 0
}

// findEmerge finds the emerge of the newest Python that python-exec has: the plain emerge may be broken while
// Python changes.
func (j *job) findEmerge() (string, bool) {
	pattern := filepath.Join(j.sys.pythonExec, "python*", emergeProgram)

	candidates, err := filepath.Glob(pattern)
	if err == nil {
		slices.SortFunc(candidates, func(one, other string) int { return compareVersions(other, one) })

		for _, candidate := range candidates {
			if accessible(candidate, executable) {
				return candidate, true
			}
		}
	}

	j.run.error("No executable emerge wrapper found in " + pattern)

	return "", false
}

// emergeArgs are the options that every emerge of the run gets.
func (j *job) emergeArgs() []string {
	return concat(j.baseArgs, j.excludeArgs, j.emergeOpts, j.binaryArgs, j.pretendArgs)
}

// emergeAction runs emerge with args, which build several packages: a package that fails leaves the others to be
// built, as in compile, unless the options of the run, which come later, say --keep-going=n.
func (j *job) emergeAction(args ...string) int {
	emerge, found := j.findEmerge()
	if !found {
		return refused
	}

	// Without -v, emerge lists nothing for glus queue to show.
	return j.buildSkipping(concat([]string{emerge, "-v", "--keep-going"}, j.emergeArgs(), args))
}

// eclean removes with glus eclean the distfiles, or the binary packages, as args say, that nothing installed needs.
func (j *job) eclean(args ...string) int {
	return j.run.pretendCommand(concat([]string{j.sys.glus, "eclean"}, j.pretendArgs, args))
}

func (j *job) ensureCrypt() int {
	_, err := os.Stat(j.sys.cryptHeader)
	if err == nil {
		return j.skip("crypt.h is present")
	}

	return j.compile("-1u", "sys-libs/libxcrypt")
}

// updateSystem updates the system set, and when that fails, the system set without its dependencies.
func (j *job) updateSystem() int {
	if j.run.dryRun || j.set.debug == yes {
		j.run.info("Conditional fallback: retry with basic system update (-u system) if the full update fails")
	}

	status := j.compile("-uDN", "system")
	// Whoever closed the list of -i wants no system update, not even the basic one.
	if status == 0 || status == interruptStatus {
		return status
	}

	j.run.warn("Full system update failed, trying basic system update")

	return j.compile("-u", "system")
}

// binaryOnly tells whether the run installs binary packages alone, with -K: it builds nothing from source.
func (j *job) binaryOnly() bool {
	return len(j.binaryArgs) > 0 && j.binaryArgs[0] == "-K"
}

// rebuildPerl builds again, with glus perl-cleaner, what a Perl update leaves behind. It builds from source: a run
// that only installs binary packages skips it, and the others leave their binary policy out.
func (j *job) rebuildPerl() int {
	if j.binaryOnly() {
		return j.skip("Binary-only policy prevents rebuilding Perl packages from source")
	}

	return j.run.pretendCommand(concat([]string{j.sys.glus, "perl-cleaner"}, j.pretendArgs,
		[]string{"--", "-v", "--fail-clean=y"}, j.baseArgs, j.excludeArgs, j.emergeOpts))
}

// rebuildDependencies builds again, with glus revdep, the packages whose programs and libraries need a library that
// is gone. The -p of a pretend run keeps glus revdep to what emerge would build.
func (j *job) rebuildDependencies() int {
	return j.run.pretendCommand(concat([]string{j.sys.glus, "revdep"}, j.pretendArgs,
		[]string{"--", "-v", "--fail-clean", "y"}, j.emergeArgs()))
}

// changeVersions re-executes systemd when the version that runs is not the one installed, as after a run, this one
// or an earlier one, that updated it: systemctl, the new one, tells both.
func (j *job) changeVersions() int {
	if j.set.pretend == yes || j.set.debug == yes || !accessible(j.sys.systemd, executable) {
		return 0
	}

	installed, status := j.run.output([]string{systemctlProgram, "--version"}, j.run.errOut)
	if status != 0 {
		return 0
	}

	running, status := j.run.output([]string{systemctlProgram, "show", "--property=Version", "--value"}, j.run.errOut)
	if status != 0 {
		return 0
	}

	target := systemdVersion(installed)
	if target == "" || strings.TrimSpace(running) == "" || strings.TrimSpace(running) == target {
		return 0
	}

	j.run.info("systemd has changed, reloading")

	return j.run.exec([]string{systemctlProgram, "daemon-reexec"}, nil, j.run.out, j.run.errOut)
}

// systemdVersion is the version that systemctl --version tells, as 257.9 for "systemd 257 (257.9)", which the
// manager tells as its Version; that of a systemd that writes no full version, as "systemd 239", is the number.
func systemdVersion(written string) string {
	first, _, _ := strings.Cut(written, "\n")
	if _, full, found := strings.Cut(first, "("); found {
		version, _, _ := strings.Cut(full, ")")

		return version
	}

	_, number, _ := strings.Cut(strings.TrimSpace(first), " ")

	return number
}

// processTime words how long a step took.
func processTime(seconds int) string {
	return "Process time: " + strconv.Itoa(seconds/secondsPerHour) + "h " +
		strconv.Itoa(seconds/secondsPerMin%secondsPerMin) + "m " + strconv.Itoa(seconds%secondsPerMin) + "s"
}

func concat(parts ...[]string) []string {
	return slices.Concat(parts...)
}

// compareVersions orders names as sort -V does for the paths of python-exec: runs of digits by their value.
func compareVersions(one, other string) int {
	for one != "" && other != "" {
		oneRun, oneRest := leadingRun(one)
		otherRun, otherRest := leadingRun(other)

		order := compareRuns(oneRun, otherRun)
		if order != 0 {
			return order
		}

		one, other = oneRest, otherRest
	}

	return len(one) - len(other)
}

// leadingRun splits name after its first run of digits or of other characters.
func leadingRun(name string) (string, string) {
	digits := name[0] >= '0' && name[0] <= '9'

	end := 1
	for end < len(name) && (name[end] >= '0' && name[end] <= '9') == digits {
		end++
	}

	return name[:end], name[end:]
}

func compareRuns(one, other string) int {
	oneNumber, oneErr := strconv.Atoi(one)
	otherNumber, otherErr := strconv.Atoi(other)

	if oneErr == nil && otherErr == nil {
		return oneNumber - otherNumber
	}

	return strings.Compare(one, other)
}
