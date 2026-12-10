package updatecmd

import (
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/debian/apt"
)

// The programs of apt and dpkg, as the summary names them.
const (
	aptGetProgram = "apt-get"
	dpkgProgram   = "dpkg"
)

// aptLockWait is how long, in seconds, apt waits for the lock of dpkg that another program holds, as apt's daily
// jobs and unattended-upgrades hold it for minutes. apt before 1.9, as Ubuntu 18.04's, does not wait: the runs
// try again then.
const aptLockWait = 600

// aptFailed is the status of apt-get when it fails.
const aptFailed = 100

// aptEnvironment is the environment of the commands of apt: they ask nothing, keep the configuration files that the
// administrator changed, and needrestart lists the services to restart without restarting them, as the runs leave
// that to the administrator on Gentoo.
func aptEnvironment(env []string) []string {
	for _, setting := range [][2]string{
		{"DEBIAN_FRONTEND", "noninteractive"},
		{"UCF_FORCE_CONFFOLD", "1"},
		{"APT_LISTCHANGES_FRONTEND", "none"},
		{"NEEDRESTART_MODE", "l"},
	} {
		env = setenv(env, setting[0], setting[1])
	}

	return env
}

// planApt lists the steps of a run on Debian and Ubuntu.
func (j *job) planApt() {
	switch j.set.command {
	case syncCommand:
		j.planListsUpdate()
	case cleanCommand:
		j.addAutoremove()
		j.addAptClean()
	case maintainCommand:
		j.planAptConfigure()
		j.planAptMaintenance()
	default:
		j.planAptUpdate()
	}
}

// planAptUpdate lists the steps of glus update: the package lists, then the upgrade of every package, which may
// install and remove packages as their dependencies change, then the maintenance. --packages-only upgrades those
// packages alone, without the rest.
func (j *job) planAptUpdate() {
	set := j.set

	if set.packagesOnly {
		j.add("Upgrade selected packages: "+set.packages, func() int {
			return j.upgrade(concat([]string{"install", "--only-upgrade", "--"}, j.packageArgs)...)
		})

		return
	}

	j.planListsUpdate()

	if set.fetch != yes {
		j.planAptConfigure()
		j.addSpaceCheck()
	}

	j.add("Upgrade packages", func() int { return j.upgrade("dist-upgrade") })

	if set.fetch != yes {
		j.planAptMaintenance()
	}
}

// planAptConfigure runs the hook before the changes and has dpkg end what an interrupted upgrade left, as apt
// refuses to go on until it does.
func (j *job) planAptConfigure() {
	if j.set.pretend != yes {
		j.addHook("Before compile hook", beforeCompile)
	}

	j.add("Configure unfinished packages", j.configurePending)
}

// planAptMaintenance checks the system after an upgrade, and cleans it when the settings ask for it.
func (j *job) planAptMaintenance() {
	set := j.set

	if set.clean == yes {
		j.addAutoremove()
	}

	if set.pretend != yes {
		if set.check == yes {
			j.add("Check dependencies", func() int { return j.aptGet(commandFlags{}, j.lockBusy, "check") })

			if set.qcheck == yes {
				j.add("Check package integrity", j.checkIntegrity)
			}
		}

		j.addHook("After compile hook", afterCompile)
	}

	if set.clean == yes {
		j.addAptClean()
	}
}

// planListsUpdate updates the package lists between the sync hooks, as the sync of Portage goes.
func (j *job) planListsUpdate() {
	const step = "Update package lists"

	if j.set.sync == no || j.set.pretend == yes {
		j.add(step, func() int { return j.skip(disabledOrPretend) })

		return
	}

	j.addSync(step, j.updateLists)
}

// updateLists runs apt-get update. One that could not download some lists exits 0, keeping the old ones: it fails
// here as apt-get fails, so that it is tried again and the run tells it.
func (j *job) updateLists() int {
	command := j.aptGetCommand("update")

	return j.retried(commandFlags{}, baseName(j.sys.aptGet), transient, command, func(out io.Writer) int {
		status := j.run.exec(command, nil, out, out)
		if status == 0 && apt.ListsFailed(j.lastOutput()) {
			return aptFailed
		}

		return status
	})
}

// addAutoremove removes the packages that nothing needs, which keep their configuration files.
func (j *job) addAutoremove() {
	j.add("Remove unused packages", func() int {
		if j.set.pretend == yes {
			return j.aptGet(commandFlags{pretendSafe: true, discard: false, warning: 0}, j.lockBusy, "-s", "autoremove")
		}

		return j.aptGet(commandFlags{}, j.lockBusy, "-y", "autoremove")
	})
}

// addAptClean removes the package archives that apt downloaded.
func (j *job) addAptClean() {
	j.add("Clean package archives", func() int { return j.aptGet(commandFlags{}, j.lockBusy, "clean") })
}

// upgrade runs apt-get with args, which install or upgrade packages, keeping the configuration files that the
// administrator changed: with --pretend, it simulates them, and with --fetch, it only downloads what they need.
func (j *job) upgrade(args ...string) int {
	switch {
	case j.set.pretend == yes:
		return j.aptGet(
			commandFlags{pretendSafe: true, discard: false, warning: 0},
			j.lockBusy,
			concat([]string{"-s"}, args)...,
		)
	case j.set.fetch == yes:
		return j.aptGet(commandFlags{}, transient, concat([]string{"-d", "-y"}, args)...)
	default:
		return j.aptGet(commandFlags{}, j.lockBusy, concat([]string{
			"-y", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold",
		}, args)...)
	}
}

// configurePending has dpkg configure the packages that an interrupted upgrade left unpacked or unconfigured. With
// --pretend, dpkg tells which it would configure, changing nothing.
func (j *job) configurePending() int {
	configure := []string{"--force-confdef", "--force-confold", "--configure", "-a"}

	if j.set.pretend == yes {
		return j.run.pretendCommand(concat([]string{j.sys.dpkg, "--no-act"}, configure))
	}

	return j.retried(commandFlags{}, baseName(j.sys.dpkg), j.lockBusy, concat([]string{j.sys.dpkg}, configure), nil)
}

// aptGet runs apt-get with args, as retried runs it.
func (j *job) aptGet(flags commandFlags, retry func(status int) bool, args ...string) int {
	return j.retried(flags, baseName(j.sys.aptGet), retry, j.aptGetCommand(args...), nil)
}

// aptGetCommand is apt-get with args, quiet for the logs and waiting for the lock of dpkg.
func (j *job) aptGetCommand(args ...string) []string {
	return concat([]string{j.sys.aptGet, "-q", "-o", "DPkg::Lock::Timeout=" + strconv.Itoa(aptLockWait)}, args)
}

// retried runs command, which the warnings and retries.log call name, through internal when it is not nil. A
// failure that retry takes for one that may pass runs it again, up to the fetch attempts and after their delay.
func (j *job) retried(
	flags commandFlags, name string, retry func(status int) bool, command []string, internal func(io.Writer) int,
) int {
	set := j.set

	for attempt := 1; ; attempt++ {
		status := j.run.command(flags, command, internal)
		if status == 0 || j.run.dryRun || set.debug == yes || attempt >= set.attempts || !retry(status) {
			return status
		}

		j.run.warn(name + " attempt " + strconv.Itoa(attempt) + "/" + strconv.Itoa(set.attempts) +
			" failed; retrying in " + strconv.Itoa(set.delay) + "s")
		j.logRetry(name + " retry after exit " + strconv.Itoa(status) + "; delay " + strconv.Itoa(set.delay) + "s\n")

		if !j.run.sleep(time.Duration(set.delay) * time.Second) {
			return refused
		}
	}
}

// lockBusy tells whether apt-get or dpkg failed because another program held the lock of dpkg.
func (j *job) lockBusy(status int) bool {
	if !transient(status) {
		return false
	}

	return apt.LockBusy(j.lastOutput())
}

// lastOutput is the log of the last command, or nothing when it cannot be read.
func (j *job) lastOutput() string {
	content, err := os.ReadFile(j.run.lastLog)
	if err != nil {
		return ""
	}

	return string(content)
}

// transient tells whether a command failed for a cause that may pass, as a mirror that does not answer: any but a
// program that could not run, or a signal.
func transient(status int) bool {
	return status != notExecutable && status != notFound && status < signalBase
}

// commandFailures are the failures that the log of a command that failed tells: on Debian and Ubuntu, those of
// apt-get and dpkg, and on Gentoo, those of emerge.
func (j *job) commandFailures(command commandRecord) ([]failure, error) {
	if !j.set.debian {
		return readFailures(command)
	}

	if command.label != aptGetProgram && command.label != dpkgProgram {
		return nil, nil
	}

	return readAptFailure(command)
}

// listsWarning tells whether line is a warning of apt-get update that could not download a package list, which
// updateLists takes for a failure.
func listsWarning(line string) bool {
	return strings.HasPrefix(line, "W: Failed to fetch") || apt.ListsFailed(line)
}

// readAptFailure reads why apt-get or dpkg failed from the log of command: the errors that they reported, each
// once, with what dpkg tells after each, and the cause that those tell, or else the exit status.
func readAptFailure(command commandRecord) ([]failure, error) {
	var lines []string

	// dpkg tells what failed on the lines that follow its error, indented, such as the script of a package.
	afterDpkg := false
	err := eachLine(command, func(line string) {
		dpkgError := strings.HasPrefix(line, "dpkg: error")
		told := strings.HasPrefix(line, "E: ") || listsWarning(line) || dpkgError ||
			afterDpkg && strings.HasPrefix(line, " ")
		afterDpkg = dpkgError || afterDpkg && told

		if text := strings.TrimSpace(line); told && !slices.Contains(lines, text) {
			lines = append(lines, text)
		}
	})

	output := strings.Join(lines, "\n")
	cause := causeOfSigns(lines)

	switch {
	case cause != "":
	case apt.LockBusy(output):
		cause = "lock held by another program"
	case apt.ListsFailed(output):
		cause = "could not download the package lists"
	default:
		cause = "exit status " + strconv.Itoa(command.status)
	}

	return []failure{{
		pkg: "", program: command.label, phase: "", cause: cause, log: "", lines: lines, context: nil,
	}}, err
}
