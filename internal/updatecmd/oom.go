package updatecmd

import (
	"cmp"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	portageconfig "github.com/inode64/glus/portage/config"
)

// oomKills is the count of the processes that the OOM killer killed since the system started, from /proc/vmstat,
// or -1 when the kernel does not tell it.
func (j *job) oomKills() int {
	content, err := os.ReadFile(j.sys.proc("vmstat"))
	if err != nil {
		return -1
	}

	number, found := lineNumber(string(content), "oom_kill ")
	if !found {
		return -1
	}

	return number
}

// buildWatchingOOM builds with build and notes what the OOM killer kills meanwhile, as a compiler that ran out of
// memory dies with a message that does not tell it. When the build fails for it, and emerge built packages in
// parallel, which compete for the memory, it builds once more without: the jobs of make stay those that MAKEOPTS
// gives each package, as one in the environment would override the limits of package.env.
func (j *job) buildWatchingOOM(options []string, build func(extra ...string) int) int {
	status, killed := j.watchedBuild(build)
	if killed == 0 || status == 0 || status >= signalBase {
		return status
	}

	processes := cli.Plural(killed, "process", "processes")
	text := "The OOM killer killed " + processes + " during the build"

	if !j.buildsInParallel(options) {
		j.run.error(text + ": lower MAKEOPTS for the package that failed in /etc/portage/package.env")

		return status
	}

	j.run.warn(text + "; building again without packages in parallel")
	j.logRetry("Build retry without packages in parallel after exit " + strconv.Itoa(status) + " and " + processes +
		" killed by the OOM killer\n")

	j.oomRetried = true

	status, killed = j.watchedBuild(build, "--jobs=1")
	if status != 0 && killed > 0 {
		j.run.error("The OOM killer killed processes again: lower MAKEOPTS for the package that failed in " +
			"/etc/portage/package.env")
	}

	return status
}

// watchedBuild builds with build, and returns its status and how many processes the OOM killer killed because of it.
func (j *job) watchedBuild(build func(extra ...string) int, extra ...string) (int, int) {
	if j.set.pretend == yes {
		return build(extra...), 0
	}

	watch := j.watchOOM()
	status := build(extra...)

	if watch == nil {
		return status, 0
	}

	kills := watch.stop()
	j.oomKilled = append(j.oomKilled, kills...)
	ofBuild, _ := partKills(kills)

	return status, len(ofBuild)
}

// buildsInParallel tells whether emerge builds packages in parallel with options, after those of
// EMERGE_DEFAULT_OPTS unless they leave them out.
func (j *job) buildsInParallel(options []string) bool {
	if slices.Contains(options, "--ignore-default-opts") {
		return parallelBuilds(options)
	}

	defaults, _ := j.portageVar(emergeOptsVar, io.Discard)

	return parallelBuilds(concat(strings.Fields(defaults), options))
}

// parallelBuilds tells whether emerge builds packages in parallel with the options words: --jobs without a count has
// no limit.
func parallelBuilds(words []string) bool {
	count, given := lastJobs(words)

	return given && count != 1
}

// lastJobs is the count of the last --jobs or -j in words, of emerge or of make, which wins, or 0 when it has no limit,
// and whether there is one.
func lastJobs(words []string) (int, bool) {
	jobs, given := 0, false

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
		if err != nil {
			number = 0
		}

		jobs, given = number, true
	}

	return jobs, given
}

// partKills parts the processes that the OOM killer killed because of the builds from the others.
func partKills(kills []oomKill) ([]oomKill, []oomKill) {
	var ofBuild, others []oomKill

	for index := range kills {
		if kills[index].ofBuild {
			ofBuild = append(ofBuild, kills[index])
		} else {
			others = append(others, kills[index])
		}
	}

	return ofBuild, others
}

// oomSummary tells the summary what the OOM killer killed during the builds, and for those that ran out of memory how
// many jobs of make to give their packages. The others count too: they tell who took the memory.
func (j *job) oomSummary() []string {
	ofBuild, others := partKills(j.oomKilled)
	colors := j.run.colors

	var lines []string

	if len(ofBuild) > 0 {
		line := "Out of memory during the builds: the OOM killer killed " +
			cli.Plural(len(ofBuild), "process", "processes")
		if j.oomRetried {
			line += ", and glus built again without packages in parallel"
		}

		line += "; lower MAKEOPTS for the heaviest packages in /etc/portage/package.env"
		lines = append(lines, colors.paint(colors.red, line))
		lines = concat(lines, j.killLines(ofBuild), j.jobsAdvice(ofBuild))
	}

	if len(others) > 0 {
		lines = append(lines, colors.paint(colors.yellow, "The OOM killer killed "+
			cli.Plural(len(others), "process", "processes")+" of other programs during the builds:"))
		lines = append(lines, j.killLines(others)...)
	}

	return lines
}

// killLines tell the processes of kills, those with the same name, account and packages in one line.
func (j *job) killLines(kills []oomKill) []string {
	names := map[int64]string{}
	for _, user := range j.accounts() {
		names[int64(user.uid)] = user.name
	}

	var (
		order  []string
		counts = map[string]int{}
		most   = map[string]oomKill{}
	)

	for index := range kills {
		kill := kills[index]
		key := strings.Join(append([]string{kill.name, strconv.FormatInt(kill.uid, 10)}, kill.packages...), "\x00")

		if counts[key] == 0 {
			order = append(order, key)
		}

		counts[key]++

		if kill.size >= most[key].size {
			most[key] = kill
		}
	}

	// A line without a name nor a package would tell nothing.
	lines := make([]string, 0, len(order))

	for _, key := range order {
		kill := most[key]
		if kill.name == "" && len(kill.packages) == 0 {
			continue
		}

		lines = append(lines, "  "+kill.describe(counts[key], names[kill.uid]))
	}

	return lines
}

// describe tells the process, killed count times, of the account user.
func (k oomKill) describe(count int, user string) string {
	text := "processes that the kernel log does not tell"

	if k.name != "" {
		text = cli.Quote(k.name) + " (" + cli.Human(k.size)
		if k.uid >= 0 {
			text += ", user " + cli.Quote(cmp.Or(user, strconv.FormatInt(k.uid, 10)))
		}

		text += ")"

		if count > 1 {
			text += " and " + strconv.Itoa(count-1) + " more"
		}
	}

	if len(k.packages) > 0 {
		text += ", while emerge built " + strings.Join(k.packages, ", ")

		if k.held > 0 {
			text += " with " + cli.Human(k.held)
		}
	}

	return text
}

// jobsAdvice tells for each package that ran out of memory how many jobs of make to build it with, and the lines of
// /etc/portage that do it. glus does not write them: the memory may have lacked for another reason.
func (j *job) jobsAdvice(kills []oomKill) []string {
	var order []string
	for index := range kills {
		order = appendNew(order, kills[index].packages)
	}

	if len(order) == 0 {
		return nil
	}

	jobs, err := j.makeJobs(order)
	if err != nil {
		return []string{"  The MAKEOPTS of these packages is unknown: " + err.Error()}
	}

	var lines []string

	for _, name := range order {
		if jobs[name] == 1 {
			lines = append(lines, "  "+name+" builds with 1 job already: it needs more memory or swap")

			continue
		}

		fewer := jobs[name]

		for index := range kills {
			if slices.Contains(kills[index].packages, name) {
				fewer = min(fewer, kills[index].fewerJobs(jobs[name]))
			}
		}

		pkg, count := packageName(name), strconv.Itoa(fewer)
		lines = append(
			lines,
			"  Build "+pkg+" with "+cli.Plural(
				fewer,
				"job",
				"jobs",
			)+" of make instead of "+strconv.Itoa(
				jobs[name],
			)+":",
			"    /etc/portage/env/jobs"+count+`.conf: MAKEOPTS="${MAKEOPTS} -j`+count+`"`,
			"    /etc/portage/package.env: "+pkg+" jobs"+count+".conf",
		)
	}

	return lines
}

// appendNew appends to names those of more that it does not have.
func appendNew[T comparable](names, more []T) []T {
	for _, name := range more {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	return names
}

// fewerJobs are the jobs of make to try when jobs ran out of memory: half of them, or as many processes as large as
// the largest one as there was memory for, when the kernel tells it and they are fewer.
func (k oomKill) fewerJobs(jobs int) int {
	const half = 2

	fewer := jobs / half
	if k.largest > 0 {
		fewer = min(fewer, int(k.held/k.largest))
	}

	return max(fewer, 1)
}

// makeJobs are the jobs that make runs for each of packages, by package.env and make.conf: as many as processors when
// they do not tell, as Portage does.
func (j *job) makeJobs(packages []string) (map[string]int, error) {
	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return nil, err
	}

	cfg, err := portageconfig.Load(root)
	if err != nil {
		return nil, err
	}

	jobs := make(map[string]int, len(packages))

	for _, name := range packages {
		cpv, parseErr := atom.ParseCPV(name)
		if parseErr != nil {
			return nil, parseErr
		}

		var target portageconfig.Version

		target.Match = cpv.Match()

		// package.env may name the slot, which only the ebuild tells.
		ebuilds, _ := cfg.Repos().Ebuilds(cpv.CP())
		for _, ebuild := range ebuilds {
			if ebuild.CPV.String() == name {
				target = portageconfig.EbuildVersion(ebuild)

				break
			}
		}

		count, _ := lastJobs(strings.Fields(cfg.PackageVar(target, "MAKEOPTS")))
		if count == 0 {
			count = runtime.NumCPU()
		}

		jobs[name] = count
	}

	return jobs, nil
}

// packageName is the category and the name of the package of name, with its version.
func packageName(name string) string {
	cpv, err := atom.ParseCPV(name)
	if err != nil {
		return name
	}

	return cpv.CP()
}
