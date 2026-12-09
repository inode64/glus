package updatecmd

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/debian/dpkg"
)

// aptLockWait is how long, in seconds, apt waits for the lock of dpkg that another program holds, as apt's daily
// jobs and unattended-upgrades hold it for minutes. apt before 1.9, as Ubuntu 18.04's, does not wait: the runs
// try again then.
const aptLockWait = 600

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
		j.add(step, func() int { return j.skip("Disabled or pretend mode") })

		return
	}

	j.addHook("Before sync hook", beforeSync)
	j.add(step, func() int { return j.aptGet(commandFlags{}, transient, "update") })
	j.addHook("After sync hook", afterSync)
}

// addAutoremove removes the packages that nothing needs, which keep their configuration files.
func (j *job) addAutoremove() {
	j.add("Remove unused packages", func() int {
		if j.set.pretend == yes {
			return j.aptGet(commandFlags{pretendSafe: true, discard: false}, j.lockBusy, "-s", "autoremove")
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
		return j.aptGet(commandFlags{pretendSafe: true, discard: false}, j.lockBusy, concat([]string{"-s"}, args)...)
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

	return j.retried(commandFlags{}, j.lockBusy, concat([]string{j.sys.dpkg}, configure))
}

// aptGet runs apt-get with args, quietly for the logs and waiting for the lock of dpkg, as retried runs it.
func (j *job) aptGet(flags commandFlags, retry func(status int) bool, args ...string) int {
	return j.retried(flags, retry,
		concat([]string{j.sys.aptGet, "-q", "-o", "DPkg::Lock::Timeout=" + strconv.Itoa(aptLockWait)}, args))
}

// retried runs command. A failure that retry takes for one that may pass runs it again, up to the fetch attempts
// and after their delay.
func (j *job) retried(flags commandFlags, retry func(status int) bool, command []string) int {
	set := j.set
	name := filepath.Base(command[0])

	for attempt := 1; ; attempt++ {
		status := j.run.command(flags, command, nil)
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

	content, err := os.ReadFile(j.run.lastLog)

	return err == nil && (apt.LockBusy(string(content)) || dpkg.LockBusy(string(content)))
}

// transient tells whether apt-get failed for a cause that may pass, as a mirror that does not answer: any but a
// program that could not run, or a signal.
func transient(status int) bool {
	return status != notExecutable && status != notFound && status < signalBase
}
