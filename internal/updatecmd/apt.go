package updatecmd

import (
	"os"
	"strconv"
	"time"

	"github.com/inode64/glus/debian/apt"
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
		j.planAptCleaning()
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

// planAptCleaning removes the packages that nothing needs, which keep their configuration files, and the package
// archives that apt downloaded.
func (j *job) planAptCleaning() {
	j.add("Remove unused packages", func() int {
		if j.set.pretend == yes {
			return j.aptGet(commandFlags{pretendSafe: true, discard: false}, j.lockBusy, "-s", "autoremove")
		}

		return j.aptGet(commandFlags{}, j.lockBusy, "-y", "autoremove")
	})
	j.add("Clean package archives", func() int { return j.aptGet(commandFlags{}, j.lockBusy, "clean") })
}

// aptGet runs apt-get with args, quietly for the logs and waiting for the lock of dpkg. A failure that retry takes
// for one that may pass runs it again, up to the fetch attempts and after their delay.
func (j *job) aptGet(flags commandFlags, retry func(status int) bool, args ...string) int {
	set := j.set
	command := concat([]string{j.sys.aptGet, "-q", "-o", "DPkg::Lock::Timeout=" + strconv.Itoa(aptLockWait)}, args)

	for attempt := 1; ; attempt++ {
		status := j.run.command(flags, command, nil)
		if status == 0 || j.run.dryRun || set.debug == yes || attempt >= set.attempts || !retry(status) {
			return status
		}

		j.run.warn("apt-get attempt " + strconv.Itoa(attempt) + "/" + strconv.Itoa(set.attempts) +
			" failed; retrying in " + strconv.Itoa(set.delay) + "s")
		j.logRetry("apt-get retry after exit " + strconv.Itoa(status) + "; delay " + strconv.Itoa(set.delay) + "s\n")

		if !j.run.sleep(time.Duration(set.delay) * time.Second) {
			return refused
		}
	}
}

// lockBusy tells whether apt-get failed because another program held the lock of dpkg.
func (j *job) lockBusy(status int) bool {
	if !transient(status) {
		return false
	}

	content, err := os.ReadFile(j.run.lastLog)

	return err == nil && apt.LockBusy(string(content))
}

// transient tells whether apt-get failed for a cause that may pass, as a mirror that does not answer: any but a
// program that could not run, or a signal.
func transient(status int) bool {
	return status != notExecutable && status != notFound && status < signalBase
}
