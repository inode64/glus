// Package historycmd implements "glus history".
package historycmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/emergelog"
)

const command = "glus history"

// defaultLogDir holds emerge.log unless EMERGE_LOG_DIR moves it.
const defaultLogDir = "/var/log"

// dateLayout writes the dates as qlop does.
const dateLayout = "2006-01-02T15:04:05"

const usage = `usage: glus history [options] [PACKAGE...]
       glus history --running [options] [PACKAGE...]
       glus history --predict [options] PACKAGE...

Tells what emerge merged and unmerged, from emerge.log, as qlop of portage-utils does: each package version, with
when it began and how long it took, in the order they finished. PACKAGE, such as sys-devel/gcc or gcc, limits it
to those packages.

With --running, it tells what emerge is merging and unmerging now, how long it has taken and how long is left.
With --predict, it tells how long merging each PACKAGE would take, from its last merges: PACKAGE may hold a
version, as =sys-devel/gcc-14.3.0, and - reads the packages that emerge --pretend lists, as in
emerge --pretend --update @world | glus history --predict -

Options:
  --root DIR      read the log of the system mounted at DIR instead of /
  --log FILE      read FILE, an absolute path of the system at DIR, instead of the emerge.log of
                  EMERGE_LOG_DIR, such as a rotated log
  --since WHEN    only what began at WHEN or later: a date such as 2026-12-01 or 2026-12-01T21:00, or a time
                  ago such as 12h, 3d or 2w
  --until WHEN    only what began before WHEN
  --last          only what the last emerge run that merged or unmerged packages did
  --autoclean     also the unmerges of the versions that merges replaced
  --average       for each package, how many times it merged, how long it took on average and the last time
  --running       what emerge is merging and unmerging now
  --predict       how long merging PACKAGE would take
  --json          write one JSON object

Merges are ">>>" and unmerges "<<<".

Exit status: 0 success, 1 a PACKAGE that nothing merged or unmerged matches, that is not merging with --running,
or with no merge to go by with --predict, 2 usage errors or a log that cannot be read, 3 incomplete: the output
could not be written.
`

var (
	errWhen    = errors.New("expected a date such as 2026-12-01 or 2026-12-01T21:00, or a time ago such as 3d")
	errModes   = errors.New("--average, --running and --predict go one at a time")
	errPredict = errors.New("--predict needs PACKAGE, or - to read what emerge --pretend lists")
	// errRelative refuses a relative --log: the log is of the system at --root, where the current directory is not.
	errRelative = errors.New("not an absolute path")
	// errSlot refuses what emerge.log cannot match: it names each package by its version alone.
	errSlot = errors.New("emerge.log does not tell slots or repositories")
	// ago is a time ago: hours, days or weeks.
	ago = regexp.MustCompile(`^(\d+)([hdw])$`)
)

const (
	day  = 24 * time.Hour
	week = 7 * day
)

// options are the options and arguments of the command.
type options struct {
	since, until time.Time
	root, log    string
	packages     []atom.Dep
	names        []string
	last         bool
	autoclean    bool
	average      bool
	running      bool
	predict      bool
	// pretend reads the packages that emerge --pretend lists from the standard input.
	pretend bool
	asJSON  bool
}

// host is what the command reads besides its arguments and the log.
type host struct {
	// now is the time, whose location the dates are read and written in.
	now   time.Time
	stdin io.Reader
	// proc is the proc file system, where the builds that run show; privileged tells whether the open files of the
	// processes of every user show there, as they do to root.
	proc       string
	privileged bool
}

type actionReport struct {
	Action  string `json:"action"`
	Package string `json:"package"`
	Started string `json:"started"`
	Seconds int64  `json:"seconds"`
	Binary  bool   `json:"binary"`
}

type averageReport struct {
	Package     string `json:"package"`
	LastStarted string `json:"last_started"`
	Merges      int    `json:"merges"`
	Average     int64  `json:"average_seconds"`
	Last        int64  `json:"last_seconds"`
}

// Run runs "glus history" with args, the arguments after the command name, and returns the exit status.
func Run(_ context.Context, args []string, stdout, stderr io.Writer) int {
	return run(args, host{now: time.Now(), stdin: os.Stdin, proc: "/proc", privileged: os.Geteuid() == 0}, stdout,
		stderr)
}

func run(args []string, sys host, stdout, stderr io.Writer) int {
	opts, err := parse(args, sys.now)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	var targets []target

	if opts.predict {
		targets, err = predictTargets(opts, sys.stdin)
		if err != nil {
			return cli.Write(stderr, command+": "+err.Error()+"\n", cli.ExitUsage)
		}
	}

	log, err := read(opts, booted(sys.proc))
	if err != nil {
		return cli.Write(stderr, command+": "+err.Error()+"\n", cli.ExitUsage)
	}

	switch {
	case opts.running:
		return showRunning(log, opts, sys, stdout, stderr)
	case opts.predict:
		return showPredictions(window(log.Actions, opts), targets, opts.asJSON, stdout, stderr)
	default:
		return showHistory(log.Actions, opts, sys.now.Location(), stdout, stderr)
	}
}

// showHistory writes the actions that the options ask for.
func showHistory(all []emergelog.Action, opts options, location *time.Location, stdout, stderr io.Writer) int {
	actions, unmatched := choose(all, opts)

	status := cli.ExitOK
	messages := make([]string, 0, len(unmatched))

	for _, index := range unmatched {
		status = cli.ExitFound

		messages = append(messages, command+": nothing merged or unmerged matches "+opts.names[index]+"\n")
	}

	var (
		text string
		err  error
	)

	switch {
	case opts.average && opts.asJSON:
		text, err = encode(map[string][]averageReport{"packages": averages(actions, location)})
	case opts.average:
		text = describeAverages(averages(actions, location))
	case opts.asJSON:
		text, err = encode(map[string][]actionReport{"actions": reports(actions, location)})
	default:
		text = describe(actions, location)
	}

	if err != nil {
		return cli.Write(stderr, command+": "+err.Error()+"\n", cli.ExitIncomplete)
	}

	return max(cli.Write(stdout, text, status), cli.Write(stderr, strings.Join(messages, ""), status))
}

func parse(args []string, now time.Time) (options, error) {
	flags := cli.Flags(command)
	root := flags.String("root", "/", "")
	log := flags.String("log", "", "")
	since := flags.String("since", "", "")
	until := flags.String("until", "", "")
	last := flags.Bool("last", false, "")
	autoclean := flags.Bool("autoclean", false, "")
	average := flags.Bool("average", false, "")
	running := flags.Bool("running", false, "")
	predict := flags.Bool("predict", false, "")
	asJSON := flags.Bool("json", false, "")

	err := flags.Parse(args)
	if err != nil {
		return options{}, err //nolint:wrapcheck // cli.Usage tells the error of flag as it is.
	}

	opts := options{
		root: *root, log: *log, last: *last, autoclean: *autoclean, average: *average, running: *running,
		predict: *predict, asJSON: *asJSON, names: flags.Args(), since: time.Time{}, until: time.Time{},
		packages: nil, pretend: false,
	}

	err = checkModes(&opts)
	if err != nil {
		return options{}, err
	}

	if opts.log != "" && !path.IsAbs(opts.log) {
		return options{}, fmt.Errorf("--log %s: %w", opts.log, errRelative)
	}

	opts.since, err = when(*since, now)
	if err != nil {
		return options{}, fmt.Errorf("--since %s: %w", *since, err)
	}

	opts.until, err = when(*until, now)
	if err != nil {
		return options{}, fmt.Errorf("--until %s: %w", *until, err)
	}

	opts.packages, err = cli.ParseAtoms(opts.names)
	if err != nil {
		return options{}, fmt.Errorf("parse arguments: %w", err)
	}

	for index, dep := range opts.packages {
		if dep.Slot != "" || dep.Repo != "" {
			return options{}, fmt.Errorf("%s: %w", opts.names[index], errSlot)
		}
	}

	return opts, nil
}

// checkModes checks that the options ask for one thing at a time, and takes "-" out of the packages to predict.
func checkModes(opts *options) error {
	modes := 0

	for _, set := range []bool{opts.average, opts.running, opts.predict} {
		if set {
			modes++
		}
	}

	if modes > 1 {
		return errModes
	}

	if opts.predict {
		opts.pretend = slices.Contains(opts.names, "-")
		opts.names = slices.DeleteFunc(slices.Clone(opts.names), func(name string) bool { return name == "-" })

		if len(opts.names) == 0 && !opts.pretend {
			return errPredict
		}
	}

	return nil
}

// when reads a date or a time ago before now; empty is the zero time.
func when(text string, now time.Time) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}

	if parts := ago.FindStringSubmatch(text); parts != nil {
		unit := map[string]time.Duration{"h": time.Hour, "d": day, "w": week}[parts[2]]

		// A duration holds some 292 years: a longer one would wrap around, as 20000 weeks to a time ahead.
		count, err := strconv.Atoi(parts[1])
		if err != nil || count > int(math.MaxInt64/unit) {
			return time.Time{}, errWhen
		}

		return now.Add(-time.Duration(count) * unit), nil
	}

	for _, layout := range []string{time.DateOnly, "2006-01-02T15:04", dateLayout} {
		parsed, err := time.ParseInLocation(layout, text, now.Location())
		if err == nil {
			return parsed, nil
		}
	}

	return time.Time{}, errWhen
}

// read reads the log of a system that booted at booted.
func read(opts options, booted time.Time) (emergelog.Log, error) {
	var none emergelog.Log

	root, err := fsroot.New(opts.root)
	if err != nil {
		return none, err
	}

	name, err := logName(root, opts.log)
	if err != nil {
		return none, err
	}

	file, err := root.Open(name)
	if err != nil {
		return none, fmt.Errorf("read the log: %w", err)
	}

	log, err := emergelog.Read(file, booted)
	closeErr := file.Close()

	if err != nil {
		return none, err
	}

	if closeErr != nil {
		return none, fmt.Errorf("read the log: %w", closeErr)
	}

	return log, nil
}

// logName is the log to read: name, or the emerge.log of EMERGE_LOG_DIR.
func logName(root *fsroot.Root, name string) (string, error) {
	if name != "" {
		return name, nil
	}

	vars, err := config.Vars(root)
	if err != nil {
		return "", err
	}

	return path.Join(cmp.Or(vars["EMERGE_LOG_DIR"], defaultLogDir), "emerge.log"), nil
}

// choose keeps the actions that the options ask for, and returns the indexes of the packages that none matches.
func choose(actions []emergelog.Action, opts options) ([]emergelog.Action, []int) {
	matched := make([]bool, len(opts.packages))
	chosen := slices.DeleteFunc(window(actions, opts), func(action emergelog.Action) bool {
		return action.Kind == emergelog.Autoclean && !opts.autoclean || !matches(opts.packages, action.CPV, matched)
	})

	return chosen, unmatchedIndexes(matched)
}

// window keeps the actions that began in the time that the options ask for.
func window(actions []emergelog.Action, opts options) []emergelog.Action {
	since := opts.since

	if opts.last {
		for _, action := range actions {
			if action.Run.After(since) {
				since = action.Run
			}
		}
	}

	return slices.DeleteFunc(slices.Clone(actions), func(action emergelog.Action) bool {
		return action.Started.Before(since) || !opts.until.IsZero() && !action.Started.Before(opts.until)
	})
}

// unmatchedIndexes are the indexes of the packages that matched nothing.
func unmatchedIndexes(matched []bool) []int {
	var unmatched []int

	for index, found := range matched {
		if !found {
			unmatched = append(unmatched, index)
		}
	}

	return unmatched
}

// matches reports whether deps match cpv, or there are none, and records in matched which ones do.
func matches(deps []atom.Dep, cpv atom.CPV, matched []bool) bool {
	found := len(deps) == 0
	match := atom.Match{Slot: atom.Slot{Main: "", Sub: ""}, Repo: "", CPV: cpv}

	for index, dep := range deps {
		if dep.Matches(match) {
			matched[index], found = true, true
		}
	}

	return found
}

func reports(actions []emergelog.Action, location *time.Location) []actionReport {
	described := make([]actionReport, 0, len(actions))
	for _, action := range actions {
		described = append(described, actionReport{
			Action: string(action.Kind), Package: action.CPV.String(),
			Started: action.Started.In(location).Format(time.RFC3339), Seconds: int64(action.Elapsed / time.Second),
			Binary: action.Binary,
		})
	}

	return described
}

// describe is a line for each action, as qlop -tv writes it.
func describe(actions []emergelog.Action, location *time.Location) string {
	lines := make([]string, 0, len(actions))
	for _, action := range actions {
		arrow := "<<<"
		if action.Kind == emergelog.Merge {
			arrow = ">>>"
		}

		lines = append(lines, action.Started.In(location).Format(dateLayout)+" "+arrow+" "+action.CPV.String()+": "+
			action.Elapsed.String()+"\n")
	}

	return strings.Join(lines, "")
}

// averages are the merges of each package, sorted by name.
func averages(actions []emergelog.Action, location *time.Location) []averageReport {
	byName := map[string]*averageReport{}

	total := map[string]int64{}

	for _, action := range actions {
		if action.Kind != emergelog.Merge {
			continue
		}

		name := action.CPV.CP()

		report := byName[name]
		if report == nil {
			report = &averageReport{Package: name, LastStarted: "", Merges: 0, Average: 0, Last: 0}
			byName[name] = report
		}

		report.Merges++
		total[name] += int64(action.Elapsed / time.Second)
		report.Last = int64(action.Elapsed / time.Second)
		report.LastStarted = action.Started.In(location).Format(time.RFC3339)
	}

	described := make([]averageReport, 0, len(byName))
	for name, report := range byName {
		report.Average = total[name] / int64(report.Merges)
		described = append(described, *report)
	}

	slices.SortFunc(described, func(a, b averageReport) int { return strings.Compare(a.Package, b.Package) })

	return described
}

func describeAverages(reports []averageReport) string {
	lines := make([]string, 0, len(reports))
	for _, report := range reports {
		lines = append(lines, report.Package+": "+cli.Plural(report.Merges, "merge", "merges")+", "+
			(time.Duration(report.Average)*time.Second).String()+" on average, "+
			(time.Duration(report.Last)*time.Second).String()+" the last time\n")
	}

	return strings.Join(lines, "")
}

func encode(value any) (string, error) {
	content, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("write JSON: %w", err)
	}

	return string(content) + "\n", nil
}
