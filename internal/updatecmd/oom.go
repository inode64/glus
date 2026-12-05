package updatecmd

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// oomKills is the count of the processes that the OOM killer killed since the system started, from /proc/vmstat,
// or -1 when the kernel does not tell it.
func (j *job) oomKills() int {
	content, err := os.ReadFile(filepath.Join(j.sys.root, "proc", "vmstat"))
	if err != nil {
		return -1
	}

	for line := range strings.Lines(string(content)) {
		if count, found := strings.CutPrefix(strings.TrimSpace(line), "oom_kill "); found {
			number, err := strconv.Atoi(count)
			if err == nil {
				return number
			}
		}
	}

	return -1
}

// buildAfterOOM handles a build that failed while the OOM killer killed processes, as a compiler that ran out of
// memory dies with a message that does not tell it. When emerge built packages in parallel, which compete for
// the memory, it builds once more without, with build: the jobs of make stay those that MAKEOPTS gives each
// package, as one in the environment would override the limits of package.env.
func (j *job) buildAfterOOM(status, before int, options []string, build func(extra ...string) int) int {
	if status == 0 || status >= signalBase || before < 0 || j.set.pretend == yes {
		return status
	}

	after := j.oomKills()
	if after <= before {
		return status
	}

	j.oomKilled += after - before
	text := "The OOM killer killed " + strconv.Itoa(after-before) + " processes during the build"

	defaults, _ := j.portageVar("EMERGE_DEFAULT_OPTS", io.Discard)
	if !parallelBuilds(concat(strings.Fields(defaults), options)) {
		j.run.error(text + ": lower MAKEOPTS for the package that failed in /etc/portage/package.env")

		return status
	}

	j.run.warn(text + "; building again without packages in parallel")
	j.logRetry("Build retry without packages in parallel after exit " + strconv.Itoa(status) + " and " +
		strconv.Itoa(after-before) + " processes killed by the OOM killer\n")

	j.oomRetried = true
	before = j.oomKills()

	status = build("--jobs=1")
	if status != 0 && j.oomKills() > before {
		j.oomKilled += j.oomKills() - before
		j.run.error("The OOM killer killed processes again: lower MAKEOPTS for the package that failed in " +
			"/etc/portage/package.env")
	}

	return status
}

// parallelBuilds tells whether emerge builds packages in parallel with the options words, the last --jobs
// winning: one without a count has no limit.
func parallelBuilds(words []string) bool {
	parallel := false

	for index, word := range words {
		var count string

		switch {
		case word == "--jobs" || word == "-j":
			if index+1 < len(words) {
				count = words[index+1]
			}
		case strings.HasPrefix(word, "--jobs="):
			count = strings.TrimPrefix(word, "--jobs=")
		case strings.HasPrefix(word, "-j"):
			count = strings.TrimPrefix(word, "-j")
		default:
			continue
		}

		number, err := strconv.Atoi(count)
		parallel = err != nil || number > 1
	}

	return parallel
}

// oomSummary tells the summary that the builds ran out of memory.
func (j *job) oomSummary() []string {
	if j.oomKilled == 0 {
		return nil
	}

	line := "Out of memory during the builds: the OOM killer killed " + strconv.Itoa(j.oomKilled) + " processes"
	if j.oomRetried {
		line += ", and glus built again without packages in parallel"
	}

	return []string{line + "; lower MAKEOPTS for the heaviest packages in /etc/portage/package.env"}
}
