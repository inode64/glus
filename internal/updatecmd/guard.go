package updatecmd

import (
	"bytes"
	"io"
	"strings"

	"github.com/inode64/glus/internal/depclean"
)

// removeUnused removes the packages that emerge --depclean selects on host, unless one of them is in use: a service
// that starts at boot, or a file that a process runs or maps. Then it removes none, and tells what world lacks:
// a world set that misses a package takes the service with it. It removes exactly what it simulated, which a
// second calculation could change. options are emerge's, before the action.
func (j *job) removeUnused(host machine, emerge string, options []string) int {
	simulated, status := j.simulateDepclean(host, emerge, options, nil)
	if status != 0 {
		return status
	}

	return j.removeSelected(host, emerge, options, depclean.Selection(simulated))
}

// simulateDepclean runs emerge --pretend --depclean on host, with options before the action and targets after it,
// and returns what it writes. A run that plans or debugs simulates nothing, and gets nothing.
func (j *job) simulateDepclean(host machine, emerge string, options, targets []string) (string, int) {
	var simulated bytes.Buffer

	simulation := host.argv(emerge, concat(options, []string{"--pretend", "--depclean"}, targets)...)

	status := j.run.command(
		commandFlags{pretendSafe: true, discard: false, warning: 0},
		simulation,
		func(out io.Writer) int {
			return j.run.exec(simulation, nil, io.MultiWriter(out, &simulated), out)
		},
	)
	if status != 0 {
		j.run.error("The simulation of depclean failed" + where(host) + ": nothing is removed")

		return "", status
	}

	if j.run.dryRun || j.run.debug {
		j.run.info(
			"Conditional: emerge --depclean of what it selects, unless a package of them is in use" + where(host),
		)
	}

	return simulated.String(), 0
}

// removeSelected removes the packages that a simulation of emerge --depclean selected on host, as
// category/name-version, unless one of them is in use.
func (j *job) removeSelected(host machine, emerge string, options, packages []string) int {
	if len(packages) == 0 {
		return 0
	}

	report, status := j.run.output(host.argv("sh", concat([]string{"-c", depclean.Script, "sh"}, packages)...),
		j.run.errOut)
	if status != 0 {
		j.run.error("Unable to tell what is in use" + where(host) + ": nothing is removed")

		return refused
	}

	blockers := depclean.Parse(report).Blockers()
	if len(blockers) > 0 {
		j.run.error("Depclean cancelled" + where(host) + ": it would remove packages in use, which world lacks:")

		for _, cpv := range packages {
			if reasons, found := blockers[cpv]; found {
				j.run.error("  " + cpv + ": " + strings.Join(reasons, "; "))
			}
		}

		j.run.error("Add them to world with emerge --noreplace and run it again")

		return refused
	}

	removal := make([]string, 0, len(packages))
	for _, cpv := range packages {
		removal = append(removal, "="+cpv)
	}

	return j.run.command(commandFlags{},
		host.argv(emerge, concat(options, []string{"--depclean"}, removal)...), nil)
}

// removeUnusedHere removes the packages that nothing needs on this system, but those that a client has: this
// system builds them for it.
func (j *job) removeUnusedHere() int {
	emerge, found := j.findEmerge()
	if !found {
		return refused
	}

	theirs, read := j.clientPackages()
	if !read {
		j.run.error("Depclean skipped: the packages of every client are needed to keep theirs")

		return refused
	}

	options := concat(j.colorArgs, j.excludeArgs, j.emergeOpts)
	for _, cp := range theirs {
		options = append(options, "--exclude="+cp)
	}

	return j.removeUnused(here(), emerge, options)
}
