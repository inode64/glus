package historycmd

import (
	"bufio"
	"bytes"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/emergelog"
)

// staleAfter is how long an unfinished action may be running: the log keeps the merges of the runs that were killed
// without a word, and qlop leaves out those that began longer ago too.
const staleAfter = 10 * day

// buildLog is where Portage writes the log of a build, below PORTAGE_TMPDIR: "portage/cat/pkg-1/temp/build.log".
const buildLog = "/temp/build.log"

// logSuffix ends the name of a build log of PORT_LOGDIR, before the suffix of its compression.
const logSuffix = ".log"

type runningReport struct {
	// Expected is how many seconds it is expected to take in all, when that is known.
	Expected *int64 `json:"expected_seconds,omitempty"`
	Action   string `json:"action"`
	Package  string `json:"package"`
	Started  string `json:"started"`
	Basis    string `json:"basis"`
	Seconds  int64  `json:"seconds"`
	Binary   bool   `json:"binary"`
}

// procView is what proc tells of the builds.
type procView struct {
	// builds are the packages that build, as category/name and with their versions; complete tells whether they are all.
	builds   map[string]bool
	complete bool
}

// mayRun tells whether action, which the log leaves unfinished, may go on: that no build of its package is seen
// proves that it does not only when every build is.
func (v procView) mayRun(action emergelog.Action) bool {
	return !v.complete || v.builds[action.CPV.CP()]
}

// showRunning writes what emerge is merging and unmerging now, from the actions of the log that have not finished.
func showRunning(log emergelog.Log, opts options, sys host, stdout, stderr io.Writer) int {
	view := viewProc(sys.proc, sys.privileged)
	begun := unfinished(log.Unfinished, opts, view, sys.now)
	candidates := slices.DeleteFunc(begun, func(action emergelog.Action) bool { return !view.mayRun(action) })

	var notes []string

	if !view.complete {
		notes = append(notes, command+": only root sees the builds of every user in /proc: what runs comes from "+
			"the log alone\n")
	}

	history := window(log.Actions, opts)
	reports := make([]runningReport, 0, len(candidates))
	matched := make([]bool, len(opts.packages))

	for _, action := range candidates {
		matches(opts.packages, action.CPV, matched)
		reports = append(reports, reportRunning(action, history, sys.now))
	}

	status := cli.ExitOK

	for _, index := range unmatchedIndexes(matched) {
		status = cli.ExitFound

		notes = append(notes, command+": "+opts.names[index]+" is not merging\n")
	}

	if len(reports) == 0 && len(opts.packages) == 0 && !opts.asJSON {
		notes = append(notes, command+": nothing is merging\n")
	}

	return answer(
		stdout,
		stderr,
		opts.asJSON,
		func() any { return map[string][]runningReport{"running": reports} },
		func() string { return describeRunning(reports, candidates, opts, sys.now.Location()) },
		strings.Join(notes, ""),
		status,
	)
}

// unfinished are the actions that may be running: the last of each package and kind that began less than staleAfter
// ago, of those that the options ask for, in the order they began, and those before it whose version view shows
// building, as two slots of a package may build at once. A merge runs while it unmerges the version that it replaces.
func unfinished(actions []emergelog.Action, opts options, view procView, now time.Time) []emergelog.Action {
	cutoff := now.Add(-staleAfter)
	seen := map[string]bool{}
	matched := make([]bool, len(opts.packages))

	var chosen []emergelog.Action

	for _, action := range slices.Backward(actions) {
		kind, version := string(action.Kind)+" ", action.CPV.String()
		name := kind + action.CPV.CP()

		if action.Started.Before(cutoff) || seen[kind+version] || seen[name] && !view.builds[version] ||
			action.Kind == emergelog.Autoclean && !opts.autoclean || !matches(opts.packages, action.CPV, matched) {
			continue
		}

		seen[name], seen[kind+version] = true, true

		chosen = append(chosen, action)
	}

	slices.Reverse(chosen)

	return chosen
}

// reportRunning tells how long action has taken and is expected to take, from history, the actions that finished.
func reportRunning(action emergelog.Action, history []emergelog.Action, now time.Time) runningReport {
	elapsed := max(now.Sub(action.Started), 0).Truncate(time.Second)
	report := runningReport{
		Action: string(action.Kind), Package: action.CPV.String(), Started: action.Started.In(now.Location()).
			Format(time.RFC3339),
		Basis: "", Expected: nil, Seconds: int64(elapsed / time.Second), Binary: action.Binary,
	}

	noun := actionNoun(action)

	like := slices.DeleteFunc(slices.Clone(history), func(done emergelog.Action) bool {
		return done.CPV.CP() != action.CPV.CP() || (done.Kind == emergelog.Merge) != (action.Kind == emergelog.Merge) ||
			done.Binary != action.Binary
	})
	if len(like) == 0 {
		report.Basis = "no " + noun + " of it to go by"

		return report
	}

	predicted := estimateFrom(like, action.CPV.Version)
	expected, measure := predicted.typical, "median"

	if elapsed >= expected {
		expected, measure = predicted.longest, "longest"
	}

	seconds := int64(expected / time.Second)
	report.Expected = &seconds
	report.Basis = predicted.phrase(measure, noun)

	return report
}

func describeRunning(reports []runningReport, actions []emergelog.Action, opts options,
	location *time.Location,
) string {
	lines := make([]string, 0, len(reports))

	for index, report := range reports {
		lines = append(
			lines,
			describeAction(
				actions[index],
				opts.took(actions[index], report.Seconds),
				location,
			)+" (running), "+report.left()+"\n",
		)
	}

	return strings.Join(lines, "")
}

// soFar tells how long the action has been running and how long is left of it.
func (r runningReport) soFar() string {
	return "for " + (time.Duration(r.Seconds) * time.Second).String() + ": " + r.left()
}

// rest is how long is left of the action, zero when that is unknown or it is past what it was expected to take.
func (r runningReport) rest() time.Duration {
	if r.Expected == nil {
		return 0
	}

	return time.Duration(max(*r.Expected-r.Seconds, 0)) * time.Second
}

// left tells how long is left of the action, or how long it is past what it was expected to take.
func (r runningReport) left() string {
	elapsed := time.Duration(r.Seconds) * time.Second

	switch {
	case r.Expected == nil:
		return "how long is left is unknown: " + r.Basis
	case time.Duration(*r.Expected)*time.Second > elapsed:
		return "about " + (time.Duration(*r.Expected)*time.Second - elapsed).String() + " left by " + r.Basis
	default:
		return (elapsed - time.Duration(*r.Expected)*time.Second).String() + " past " + r.Basis
	}
}

// viewProc reads proc. A process that is not privileged sees the open files of the processes of its own user only:
// the builds that it finds are not all, as a binary merge or an unmerge shows only by the log that it writes. As in
// qlop, a build shows as a sandbox that names it, "[cat/pkg-1] sandbox", or as a process that writes its build log.
func viewProc(proc string, privileged bool) procView {
	view := procView{builds: map[string]bool{}, complete: false}

	root, err := fsroot.New(proc)
	if err != nil {
		return view
	}

	entries, err := root.ReadDir("/")
	if err != nil {
		return view
	}

	for _, entry := range entries {
		if strings.Trim(entry.Name(), "0123456789") == "" {
			processBuild(root, "/"+entry.Name(), view.builds)
		}
	}

	view.complete = privileged

	return view
}

// booted is when the system booted, from the btime line of stat in proc, or the zero time when that is unknown:
// nothing that began before runs, as after the system went down in the middle of a run.
func booted(proc string) time.Time {
	root, err := fsroot.New(proc)
	if err != nil {
		return time.Time{}
	}

	stat, err := root.ReadFile("/stat")
	if err != nil {
		return time.Time{}
	}

	scanner := bufio.NewScanner(bytes.NewReader(stat))
	for scanner.Scan() {
		if seconds, found := strings.CutPrefix(scanner.Text(), "btime "); found {
			boot, err := strconv.ParseInt(seconds, 10, 64)
			if err == nil {
				return time.Unix(boot, 0)
			}
		}
	}

	return time.Time{}
}

// processBuild records in found the package that the process of dir builds, if any.
func processBuild(root *fsroot.Root, dir string, found map[string]bool) {
	cmdline, err := root.ReadFile(dir + "/cmdline")
	if name, isTitle := strings.CutPrefix(string(cmdline), "["); err == nil && isTitle {
		if name, _, isTitle = strings.Cut(name, "] sandbox"); isTitle && addBuild(found, name) {
			return
		}
	}

	links, err := root.ReadDir(dir + "/fd")
	if err != nil {
		return
	}

	for _, link := range links {
		target, err := root.Readlink(dir + "/fd/" + link.Name())
		if err == nil {
			addBuild(found, logBuild(target))
		}
	}
}

// logBuild is the package version, "cat/pkg-1", whose build writes the log at target: the build.log below
// PORTAGE_TMPDIR, or one of PORT_LOGDIR, "cat:pkg-1:20261206-101500.log" or with FEATURES=split-log
// "build/cat/pkg-1:20261206-101500.log", any of them compressed; or empty.
func logBuild(target string) string {
	if extension := path.Ext(target); extension != logSuffix &&
		strings.HasSuffix(strings.TrimSuffix(target, extension), logSuffix) {
		target = strings.TrimSuffix(target, extension)
	}

	if dir, found := strings.CutSuffix(target, buildLog); found {
		return path.Base(path.Dir(dir)) + "/" + path.Base(dir)
	}

	name, found := strings.CutSuffix(path.Base(target), logSuffix)
	if !found {
		return ""
	}

	first, rest, found := strings.Cut(name, ":")
	if !found {
		return ""
	}

	if version, _, found := strings.Cut(rest, ":"); found {
		return first + "/" + version
	}

	// With FEATURES=split-log, the log is build/cat/pkg-1:20261206-101500.log.
	if dir := path.Dir(target); path.Base(path.Dir(dir)) == "build" {
		return path.Base(dir) + "/" + first
	}

	return ""
}

// addBuild records the package of name, "cat/pkg-1", and its version in found, and reports whether it is one.
func addBuild(found map[string]bool, name string) bool {
	cpv, err := atom.ParseCPV(name)
	if err != nil {
		return false
	}

	found[cpv.CP()], found[cpv.String()] = true, true

	return true
}
