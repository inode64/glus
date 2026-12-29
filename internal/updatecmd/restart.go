package updatecmd

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/stale"
)

// staleProcesses are the commands outside the services that the summary names: the rest are counted.
const staleProcesses = 10

// staleSummary words what still runs the old code after a run that merges: the services to restart, the other
// processes, the reboot that the packages of Debian and Ubuntu ask for, and a newer kernel to reboot into.
func (j *job) staleSummary() []string {
	if j.set.command != updateCommand && j.set.command != maintainCommand {
		return nil
	}

	var lines []string

	services, others, _ := staleWords(j.sys.root)
	if len(services) > 0 {
		lines = append(lines, "Services that run replaced files, to restart: "+strings.Join(services, ", "))
	}

	if len(others) > 0 {
		line := "Other processes that run replaced files: " + strings.Join(others[:min(len(others), staleProcesses)],
			", ")
		if left := len(others) - staleProcesses; left > 0 {
			line += " … " + strconv.Itoa(left) + " more"
		}

		lines = append(lines, line)
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return append(lines, kernelSummary(stale.ReadKernel(j.sys.root))...)
	}

	if j.set.debian {
		lines = append(lines, rebootRequired(root)...)
	}

	// A container runs the kernel of its host, and has neither its image nor its modules.
	if distro.Container(root) {
		return lines
	}

	return append(lines, kernelSummary(stale.ReadKernel(j.sys.root))...)
}

// rebootRequiredFile is where the packages of Debian and Ubuntu ask for a reboot; the file with ".pkgs" after its
// name names them.
const rebootRequiredFile = "/run/reboot-required"

// rebootRequired words the reboot that the packages of Debian and Ubuntu asked for in /run/reboot-required, with
// the packages that reboot-required.pkgs names, each once.
func rebootRequired(root *fsroot.Root) []string {
	_, err := root.Lstat(rebootRequiredFile)
	if err != nil {
		return nil
	}

	required := []string{"Reboot required, as " + rebootRequiredFile + " tells"}

	// The packages are a detail: without them, the reboot is still told.
	content, err := root.ReadFile(rebootRequiredFile + ".pkgs")
	if err != nil {
		return required
	}

	var packages []string

	for name := range strings.FieldsSeq(string(content)) {
		if !slices.Contains(packages, name) {
			packages = append(packages, name)
		}
	}

	if len(packages) == 0 {
		return required
	}

	return []string{"Reboot required by the packages " + strings.Join(packages, ", ")}
}

// staleWords name the services of the system at root that run replaced files, with their commands, and the commands of
// the other processes that do, each with its PIDs, in the order of the first, and count these processes. A process
// chooses the name of its command, which must not write lines of the summary.
func staleWords(root string) ([]string, []string, int) {
	var (
		commands []string
		count    int
	)

	// The PIDs of each command outside the services, such as the agetty of each terminal.
	pids := map[string][]string{}

	// The commands of each service, as a service of OpenRC also holds what it started, such as the shells of
	// sshd's sessions, which its restart does not replace.
	services := map[string][]string{}

	for _, process := range stale.Processes(root) {
		name := cli.Quote(process.Name)

		switch {
		case process.Service == "":
			if pids[name] == nil {
				commands = append(commands, name)
			}

			pids[name] = append(pids[name], strconv.Itoa(process.PID))
			count++
		case !slices.Contains(services[process.Service], name):
			services[process.Service] = append(services[process.Service], name)
		}
	}

	words := make([]string, 0, len(services))
	for _, name := range slices.Sorted(maps.Keys(services)) {
		words = append(words, serviceWord(name, services[name]))
	}

	others := make([]string, 0, len(commands))
	for _, name := range commands {
		others = append(others, strings.Join(pids[name], " ")+" ("+name+")")
	}

	return words, others, count
}

// serviceWord names a service with its commands, unless its only one is named as the service.
func serviceWord(name string, commands []string) string {
	if len(commands) == 1 && commands[0] == strings.TrimSuffix(name, ".service") {
		return name
	}

	slices.Sort(commands)

	return name + " (" + strings.Join(commands, ", ") + ")"
}

func kernelSummary(kernel stale.Kernel) []string {
	var lines []string

	if kernel.Pending() {
		lines = append(lines, "Reboot pending: the kernel "+kernel.Running+" runs, and "+kernel.Newest+
			" is installed")
	}

	if kernel.ModulesGone {
		lines = append(lines, "The modules of the running kernel "+kernel.Running+
			" are gone: it cannot load one that it did not load yet")
	}

	return lines
}
