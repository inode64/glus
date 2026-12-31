// Package historycmd implements "glus history".
package historycmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/emergelog"
)

const command = "glus history"

// defaultLogDir holds emerge.log unless EMERGE_LOG_DIR moves it.
const defaultLogDir = "/var/log"

// dateLayout accepts the local ISO dates used by --since and --until.
const dateLayout = "2006-01-02T15:04:05"

const usage = `usage: glus history [options] [PACKAGE...]
       glus history --running [options] [PACKAGE...]
       glus history --predict [options] PACKAGE...

Tells what emerge merged and unmerged, from emerge.log, one line per package in completion order:
date (step/total) seconds category/package previous-version -> version
Unmerges end in "version -> delete". PACKAGE, such as sys-devel/gcc or gcc, limits it to those packages.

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
  --date WHEN     like --since; a second --date sets --until (default: now)
                  accepts dates, today, yesterday, or a time ago such as "3 days ago"
  --last          only what the last emerge run that merged or unmerged packages did
  --limit N       show at most N actions after filtering and ordering (0: no limit)
  --reverse       show actions in reverse completion order, newest first
  --autoclean     also the unmerges of the versions that merges replaced
  --average       for each package, how many times it merged, how long it took on average and the last time
  -t, --time      tell how long each took as 1h2m3s instead of in seconds, "binary" before the time of a binary
                  package, and how long all the builds took, one after another
  -c, --running   what emerge is merging and unmerging now; -ct and -tc also work
  --predict       how long merging PACKAGE would take
  --json          write one JSON object

Dates use local time. A previous version of "-" means no replacement was recorded or it was ambiguous;
"(-/-)" means the log gives no batch position, as for unmerges. --date cannot be mixed with --since or --until.
--limit and --reverse are for completed actions, not --average, --running or --predict.

On Debian and Ubuntu, it tells what dpkg installed, upgraded, removed and purged, from dpkg.log and the older logs
that logrotate keeps beside it, or from --log alone, one line per package in the order dpkg began them:
date package previous-version -> version
Removals end in "version -> remove" or "version -> purge". PACKAGE holds the wildcards of the shell and may end in
:ARCH, as dpkg-query takes it. dpkg.log tells no durations, so --time, --average, --running, --predict and
--autoclean are only for Gentoo. --last takes the last run, and the runs of dpkg less than five minutes apart, as apt
starts them for one upgrade, make one.

Exit status: 0 success, 1 a PACKAGE that nothing merged or unmerged matches, that is not merging with --running,
or with no merge to go by with --predict, 2 usage errors or a log that cannot be read, 3 incomplete: the output
could not be written.
`

var (
	errModes       = errors.New("--average, --running and --predict go one at a time")
	errPredict     = errors.New("--predict needs PACKAGE, or - to read what emerge --pretend lists")
	errLimit       = errors.New("--limit must be zero or a positive integer")
	errActionOrder = errors.New("--limit and --reverse cannot be combined with --average, --running or --predict")
	// errRelative refuses a relative --log: the log is of the system at --root, where the current directory is not.
	errRelative = errors.New("not an absolute path")
	// errSlot refuses what emerge.log cannot match: it names each package by its version alone.
	errSlot = errors.New("emerge.log does not tell slots or repositories")
)

const (
	day  = 24 * time.Hour
	week = 7 * day
)

// options are the options and arguments of the command.
type options struct {
	since, until time.Time
	// lastRun is when the last run of the log began, the one that last asks for.
	lastRun   time.Time
	root, log string
	packages  []atom.Dep
	names     []string
	limit     int
	hasUntil  bool
	reverse   bool
	last      bool
	autoclean bool
	average   bool
	running   bool
	predict   bool
	// times tells how long each action took as a duration, and how long the builds took in all.
	times bool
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
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, host{now: time.Now(), stdin: os.Stdin, proc: "/proc", privileged: os.Geteuid() == 0},
		stdout, stderr)
}

// Validate checks arguments without opening a log or reading standard input. MCP uses the same parser as the CLI.
func Validate(args []string) error {
	opts, err := parse(args, time.Now())
	if err != nil {
		return err
	}

	// A root that cannot be read is told when the history runs.
	if distro.DetectDir(opts.root).Family == distro.Debian {
		return checkDpkg(opts)
	}

	_, err = gentooPackages(opts.names)

	return err
}

func run(ctx context.Context, args []string, sys host, stdout, stderr io.Writer) int {
	opts, err := parse(args, sys.now)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	root, err := fsroot.New(opts.root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	if distro.Detect(root).Family == distro.Debian {
		return runDpkg(ctx, root, opts, sys.now.Location(), stdout, stderr)
	}

	opts.packages, err = gentooPackages(opts.names)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	var targets []target

	if opts.predict {
		targets, err = predictTargets(opts, sys.stdin)
		if err != nil {
			return cli.Fail(stderr, command, err, cli.ExitUsage)
		}
	}

	log, err := read(root, opts.log, booted(sys.proc))
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	opts.lastRun = log.LastRun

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
	actions = opts.arrange(actions)
	messages, status := unmatchedNotes(opts.names, unmatched, "nothing merged or unmerged matches ")

	if opts.average {
		found := averages(actions, location)

		return answer(stdout, stderr, opts.asJSON,
			func() any { return map[string][]averageReport{"packages": found} },
			func() string { return describeAverages(found) }, messages, status)
	}

	if opts.times && !opts.asJSON {
		messages += buildTotal(actions)
	}

	return answer(stdout, stderr, opts.asJSON,
		func() any { return map[string][]actionReport{"actions": reports(actions, location)} },
		func() string { return describe(actions, opts, location) }, messages, status)
}

// A long log can have thousands of actions. Build only the requested representation.
func answer(stdout, stderr io.Writer, asJSON bool, data func() any, words func() string, notes string, status int) int {
	var written int
	if asJSON {
		written = cli.WriteJSON(stdout, stderr, command, data(), status)
	} else {
		written = cli.Write(stdout, words(), status)
	}

	return max(written, cli.Write(stderr, notes, status))
}

// arrange orders the actions as the options ask: the newest first with --reverse, and at most --limit of them.
func (opts *options) arrange[A any](actions []A) []A {
	if opts.reverse {
		slices.Reverse(actions)
	}

	if opts.limit > 0 {
		actions = actions[:min(opts.limit, len(actions))]
	}

	return actions
}

// unmatchedNotes tells, after what, each of names that unmatched indexes, and the exit status that they make.
func unmatchedNotes(names []string, unmatched []int, what string) (string, int) {
	if len(unmatched) == 0 {
		return "", cli.ExitOK
	}

	notes := make([]string, 0, len(unmatched))
	for _, index := range unmatched {
		notes = append(notes, command+": "+what+names[index]+"\n")
	}

	return strings.Join(notes, ""), cli.ExitFound
}

func parse(args []string, now time.Time) (options, error) {
	var (
		opts         options
		since, until string
		dates        []string
		// runningTimes is of the short forms of both options together, as genlop takes them.
		runningTimes bool
	)

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.StringVar(&opts.log, "log", "", "")
	flags.Func("since", "", dateOption(&since))
	flags.Func("until", "", dateOption(&until))
	flags.BoolVar(&opts.last, "last", false, "")
	flags.IntVar(&opts.limit, "limit", 0, "")
	flags.BoolVar(&opts.reverse, "reverse", false, "")
	flags.BoolVar(&opts.autoclean, "autoclean", false, "")
	flags.BoolVar(&opts.average, "average", false, "")
	flags.BoolVar(&opts.predict, "predict", false, "")
	flags.BoolVar(&opts.asJSON, "json", false, "")
	cli.BoolFlag(flags, &opts.running, "c", "running")
	cli.BoolFlag(flags, &opts.times, "t", "time")
	cli.BoolFlag(flags, &runningTimes, "ct", "tc")
	flags.Func("date", "", func(value string) error {
		dates = append(dates, value)

		return nil
	})

	err := flags.Parse(args)
	if err != nil {
		return options{}, err //nolint:wrapcheck // cli.Usage tells the error of flag as it is.
	}

	opts.names = flags.Args()
	opts.running = opts.running || runningTimes
	opts.times = opts.times || runningTimes

	err = checkOptions(&opts)
	if err != nil {
		return options{}, err
	}

	err = setDates(&opts, since, until, dates, now)
	if err != nil {
		return options{}, err
	}

	return opts, nil
}

// gentooPackages reads names as the atoms that emerge.log can match.
func gentooPackages(names []string) ([]atom.Dep, error) {
	packages, err := cli.ParseAtoms(names)
	if err != nil {
		return nil, fmt.Errorf("parse arguments: %w", err)
	}

	for index, dep := range packages {
		if dep.Slot != "" || dep.Repo != "" {
			return nil, fmt.Errorf("%s: %w", names[index], errSlot)
		}
	}

	return packages, nil
}

// checkOptions keeps output controls from changing prediction samples, and takes "-" out of the packages to predict.
func checkOptions(opts *options) error {
	if opts.log != "" && !path.IsAbs(opts.log) {
		return fmt.Errorf("--log %s: %w", opts.log, errRelative)
	}

	if opts.limit < 0 {
		return errLimit
	}

	modes := 0

	for _, set := range []bool{opts.average, opts.running, opts.predict} {
		if set {
			modes++
		}
	}

	if modes > 1 {
		return errModes
	}

	if modes > 0 && (opts.limit > 0 || opts.reverse) {
		return errActionOrder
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

// read reads the log of root, name or the emerge.log of EMERGE_LOG_DIR, of a system that booted at booted.
func read(root *fsroot.Root, name string, booted time.Time) (emergelog.Log, error) {
	var none emergelog.Log

	name, err := logName(root, name)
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
	return opts.within(actions, func(action emergelog.Action) (time.Time, time.Time) {
		return action.Run, action.Started
	})
}

// within returns a private slice so callers can filter and reorder it without changing the log.
// times gives the start of the run and of the action itself.
func (opts *options) within[A any](actions []A, times func(A) (time.Time, time.Time)) []A {
	return slices.DeleteFunc(slices.Clone(actions), func(action A) bool {
		run, started := times(action)

		return opts.last && !run.Equal(opts.lastRun) || started.Before(opts.since) ||
			opts.hasUntil && !started.Before(opts.until)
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
	match := cpv.Match()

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

// describe keeps each action on one line, including its batch position and version transition.
func describe(actions []emergelog.Action, opts options, location *time.Location) string {
	lines := make([]string, 0, len(actions))
	for _, action := range actions {
		lines = append(
			lines,
			describeAction(action, opts.took(action, int64(action.Elapsed/time.Second)), location)+"\n",
		)
	}

	return strings.Join(lines, "")
}

// took tells that action took seconds, or with --time, how long that is, as the other commands tell build times.
func (opts *options) took(action emergelog.Action, seconds int64) string {
	if !opts.times {
		return strconv.FormatInt(seconds, 10)
	}

	took := (time.Duration(seconds) * time.Second).String()
	if action.Binary {
		return binaryTime + took
	}

	return took
}

// buildTotal tells how long the builds of actions took, one after another, or nothing without any: neither a binary
// package nor an unmerge builds.
func buildTotal(actions []emergelog.Action) string {
	var took time.Duration

	built := false

	for _, action := range actions {
		if action.Kind == emergelog.Merge && !action.Binary {
			took += action.Elapsed
			built = true
		}
	}

	if !built {
		return ""
	}

	return command + ": build time: " + took.String() + "\n"
}

func describeAction(action emergelog.Action, took string, location *time.Location) string {
	progress := "(-/-)"
	if action.Step > 0 && action.Total > 0 {
		progress = fmt.Sprintf("(%d/%d)", action.Step, action.Total)
	}

	previous, next := cmp.Or(action.Previous, "-"), strings.TrimPrefix(action.CPV.PF(), action.CPV.Name+"-")
	if action.Kind != emergelog.Merge {
		previous, next = next, "delete"
	}

	return fmt.Sprintf("%s %s %s %s %s -> %s", action.Started.In(location).Format(time.ANSIC), progress,
		took, action.CPV.CP(), previous, next)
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
