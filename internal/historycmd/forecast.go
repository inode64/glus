package historycmd

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/emergelog"
)

// Forecast is how long merges are expected to take, one after another, by the merges like them that the emerge log
// keeps.
type Forecast struct {
	// Total is the time of the Known merges, of Packages in all: the others never merged like that.
	Total    time.Duration
	Known    int
	Packages int
}

// Progress is what emerge does for a command that runs.
type Progress struct {
	// Running are the merges and unmerges that run, each with how long is left.
	Running []string
	// Queue are the merges that the command lists and that run, and then those that have not begun.
	Queue []Merge
	// Left are the merges that the command lists and have not begun.
	Left Forecast
}

// String tells the forecast, as "about 35m0s for 5 of 6 packages, merged one after another".
func (f Forecast) String() string {
	if f.Known == 0 {
		return "unknown: " + cli.Plural(f.Packages, "package has", "packages have") + " no merge to go by"
	}

	counted := cli.Plural(f.Packages, "package", "packages")
	if f.Known < f.Packages {
		counted = strconv.Itoa(f.Known) + " of " + counted
	}

	return "about " + f.Total.String() + " for " + counted + ", merged one after another"
}

// LastUpdate is when the last emerge run that updated world or the system, and ended well, began, as the emerge log
// of root tells it: the zero time without one, or without a log.
func LastUpdate(root *fsroot.Root) (time.Time, error) {
	log, err := read(root, "", time.Time{})
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}

	return log.Updated, err
}

// Estimate tells how long merging versions is expected to take, from the emerge log of root: each as its last merge
// was, built or from its binary package.
func Estimate(root *fsroot.Root, versions []atom.CPV) (Forecast, error) {
	log, err := read(root, "", time.Time{})
	if err != nil {
		return Forecast{}, err
	}

	targets := make([]target, 0, len(versions))

	for _, cpv := range versions {
		if wanted, valid := mergeOf(cpv, asLast); valid {
			targets = append(targets, wanted)
		}
	}

	return forecast(log.Actions, targets), nil
}

// Follow tells what emerge does for a command that began at since, from the emerge log of root and the builds that
// show in /proc, and how long the merges that listed, the output of the command, lists and have not begun are
// expected to take. building are the versions that the command tells that it builds now: no process shows the build of
// a package between two of its phases.
func Follow(root *fsroot.Root, since time.Time, listed io.Reader, building []string) (Progress, error) {
	sys := host{now: time.Now(), stdin: listed, proc: "/proc", privileged: os.Geteuid() == 0}

	return follow(root, sys, since, building)
}

func follow(root *fsroot.Root, sys host, since time.Time, building []string) (Progress, error) {
	log, err := read(root, "", booted(sys.proc))
	if err != nil {
		return Progress{}, err
	}

	// The log tells the second in which an action began.
	since = since.Truncate(time.Second)
	view := viewProc(sys.proc, sys.privileged)
	progress := Progress{Running: nil, Queue: nil, Left: Forecast{}}
	// begun are the versions that the command merged, merges, or failed to merge.
	begun := map[string]bool{}
	running := map[string]runningReport{}

	for _, action := range slices.Concat(log.Actions, log.Unfinished) {
		if action.Kind == emergelog.Merge && !action.Started.Before(since) {
			begun[action.CPV.String()] = true
		}
	}

	for _, action := range unfinished(log.Unfinished, options{}, sys.now) {
		if !action.Started.Before(since) &&
			(view.mayRun(action) || slices.Contains(building, action.CPV.String())) {
			report := reportRunning(action, log.Actions, sys.now)
			progress.Running = append(progress.Running, describeProgress(action, report))

			if action.Kind == emergelog.Merge {
				running[report.Package] = report
			}
		}
	}

	targets, err := readPretend(sys.stdin)
	if err != nil {
		return progress, err
	}

	progress.Queue, progress.Left = left(queueOf(log.Actions, targets), running, begun)

	return progress, nil
}

// left are the merges of listed that run, with what running tells of them, and then those that have not begun, with
// how long these are expected to take.
func left(listed []Merge, running map[string]runningReport, begun map[string]bool) ([]Merge, Forecast) {
	var merging, waiting []Merge

	for _, merge := range listed {
		report, runs := running[merge.Package]

		switch {
		case runs:
			merge.Running, merge.Time = report.soFar(), report.rest()
			merging = append(merging, merge)
		case !begun[merge.Package]:
			waiting = append(waiting, merge)
		}
	}

	return append(merging, waiting...), Total(waiting)
}

// forecast adds up how long merging each of targets is expected to take, from actions.
func forecast(actions []emergelog.Action, targets []target) Forecast {
	total := Forecast{Total: 0, Known: 0, Packages: len(targets)}
	if len(targets) == 0 {
		return total
	}

	merges := mergesOf(actions, targets)

	for _, wanted := range targets {
		if predicted := predict(merges[wanted.dep.CP()], wanted); predicted.missing == "" {
			total.Total += predicted.estimate.typical
			total.Known++
		}
	}

	return total
}

// mergesOf are the merges of the package of each of targets, by its name, in the order of actions. The callers use
// mergeOf, so each target names one package, including its category: its merges are found without scanning the
// entire log for every target.
func mergesOf(actions []emergelog.Action, targets []target) map[string][]emergelog.Action {
	merges := make(map[string][]emergelog.Action, len(targets))
	for _, wanted := range targets {
		merges[wanted.dep.CP()] = nil
	}

	for _, action := range actions {
		name := action.CPV.CP()
		if previous, wanted := merges[name]; wanted && action.Kind == emergelog.Merge {
			merges[name] = append(previous, action)
		}
	}

	return merges
}

// describeProgress tells an action that runs, as "Merge of sys-devel/gcc-14.3.0 (1 of 3), for 10m0s: about 20m0s
// left by the median of its last 3 merges of 14.3.0".
func describeProgress(action emergelog.Action, report runningReport) string {
	noun := actionNoun(action)

	line := strings.ToUpper(noun[:1]) + noun[1:] + " of " + report.Package
	if action.Total > 0 {
		line += " (" + strconv.Itoa(action.Step) + " of " + strconv.Itoa(action.Total) + ")"
	}

	return line + ", " + report.soFar()
}
