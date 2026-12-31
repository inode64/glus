package updatecmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/historycmd"
)

const metricsUsage = `usage: glus metrics [--log-dir DIR]

Writes what glus already knows as metrics of Prometheus: whether a run is in progress, when the last runs of glus
update, sync, clean, maintain and clients started and how they ended, when the system was last updated, and how old its
repositories are. It changes nothing, takes no lock, and leaves the checks that search the system to glus doctor. It
leaves out what it cannot read, and tells why on standard error.

Options:
  --log-dir DIR   the run logs, instead of log_dir of glus.yml or /var/log/glus

Run it as the user that runs glus, whose lock and logs it reads.

Exit status: 0 success, 2 usage errors, 3 nothing could be read.
`

// metricsTimeout bounds glus metrics: a shared tree whose server is gone blocks what reads it.
const metricsTimeout = 30 * time.Second

var errMetricsTimeout = errors.New("a reading did not end in " + metricsTimeout.String())

// metric is a gauge with a value for each command of glus, or one alone for no command.
type metric struct {
	values map[string]float64
	name   string
	help   string
}

// reading are the metrics that a part of glus metrics read, and why it could not read the rest.
type reading struct {
	err     error
	metrics []metric
}

// Metrics runs "glus metrics" with args, the arguments after the command name, and returns the exit status.
func Metrics(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return showMetrics(ctx, args, os.Environ(), stdout, stderr, defaultSystem())
}

func showMetrics(ctx context.Context, args, env []string, stdout, stderr io.Writer, sys *system) int {
	flags := cli.Flags(metricsCommand)
	logDir := flags.String("log-dir", "", "")

	err := cli.ParseNoArgs(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, metricsCommand, metricsUsage, err)
	}

	examined, problem := newDoctor(metricsCommand, env, stderr, sys, *logDir)
	if examined == nil {
		return cli.Write(stderr, metricsCommand+": "+problem+"\n", cli.ExitUsage)
	}

	ctx, cancel := context.WithTimeoutCause(ctx, metricsTimeout, errMetricsTimeout)
	defer cancel()

	metrics, problems := gather(ctx, examined.runMetrics, examined.treeMetrics)
	notes := strings.Join(cli.Notes(metricsCommand, problems), "")

	if len(metrics) == 0 {
		return cli.Write(stderr, notes, cli.ExitIncomplete)
	}

	return cli.Report(stdout, stderr, exposition(metrics), notes, cli.ExitOK)
}

// gather reads the metrics of parts until ctx ends, and tells what could not be read.
func gather(ctx context.Context, parts ...func(context.Context) reading) ([]metric, []string) {
	readings := make(chan reading, len(parts))

	for _, part := range parts {
		go func() { readings <- part(ctx) }()
	}

	var (
		metrics  []metric
		problems []string
	)

	for range parts {
		select {
		case one := <-readings:
			metrics = append(metrics, one.metrics...)

			if one.err != nil {
				problems = append(problems, one.err.Error())
			}
		case <-ctx.Done():
			return metrics, append(problems, context.Cause(ctx).Error())
		}
	}

	return metrics, problems
}

// exposition writes metrics in the text format of Prometheus, by name.
func exposition(metrics []metric) string {
	slices.SortFunc(metrics, func(one, other metric) int { return strings.Compare(one.name, other.name) })

	var lines []string

	for _, item := range metrics {
		if len(item.values) == 0 {
			continue
		}

		lines = append(lines, "# HELP "+item.name+" "+item.help, "# TYPE "+item.name+" gauge")

		for _, command := range slices.Sorted(maps.Keys(item.values)) {
			label := ""
			if command != "" {
				label = `{command="` + command + `"}`
			}

			lines = append(lines, item.name+label+" "+strconv.FormatFloat(item.values[command], 'f', -1, 64))
		}
	}

	return strings.Join(lines, "\n") + "\n"
}

// single is a metric with one value.
func single(name, help string, value float64) metric {
	return metric{name: name, help: help, values: map[string]float64{"": value}}
}

// truth is the value of a metric that is 1 or 0.
func truth(holds bool) float64 {
	if holds {
		return 1
	}

	return 0
}

// runMetrics tell the last run of each command, by the lock and the run logs, and the last update of the system.
func (d *doctor) runMetrics(context.Context) reading {
	runs, err := d.runs()
	if err != nil {
		return reading{metrics: nil, err: err}
	}

	return d.metricsForRuns(runs)
}

// metricsForRuns omits only the measurements that depend on an unreadable run.
func (d *doctor) metricsForRuns(runs []runRecord) reading {
	started, ended, took, succeeded := map[string]float64{}, map[string]float64{}, map[string]float64{},
		map[string]float64{}

	var problems []error

	for _, command := range runCommands() {
		last, success := lastRuns(runs, command)
		if last == nil {
			continue
		}

		if last.problem != nil {
			problems = append(problems, last.problem)

			continue
		}

		started[command], ended[command] = float64(last.started.Unix()), truth(last == success)

		// A run that was cut short has no duration.
		duration, cut := time.ParseDuration(last.duration)
		if cut == nil {
			took[command] = duration.Seconds()
		}

		switch {
		case success == nil:
		case success.problem != nil:
			problems = append(problems, success.problem)
		default:
			succeeded[command] = float64(success.started.Unix())
		}
	}

	metrics := []metric{
		single("glus_run_in_progress", "Whether a run of glus is in progress.", truth(d.locked)),
		{
			name: "glus_last_run_start_timestamp_seconds", values: started,
			help: "When the last run of the command that ended or was cut short started.",
		},
		{name: "glus_last_run_success", values: ended, help: "Whether the last run of the command succeeded."},
		{
			name:   "glus_last_run_duration_seconds",
			values: took,
			help:   "How long the last run of the command took, unless it was cut short.",
		},
		{
			name: "glus_last_successful_run_start_timestamp_seconds", values: succeeded,
			help: "When the last run of the command that succeeded started.",
		},
	}

	updated, err := d.lastUpdated(runs)
	if err == nil && !updated.IsZero() {
		metrics = append(metrics, single("glus_last_system_update_timestamp_seconds",
			"When the last update of the system that succeeded started, with glus update or with emerge.",
			float64(updated.Unix())))
	}

	return reading{metrics: metrics, err: errors.Join(append(problems, err)...)}
}

// lastUpdated is when the last update of the system that ended well started, with glus update or with emerge, whatever
// failed since: the zero time without one.
func (d *doctor) lastUpdated(runs []runRecord) (time.Time, error) {
	var latest time.Time

	_, success := lastRuns(runs, updateCommand)
	// The reading already includes the error. An older success could give a stale timestamp.
	if success != nil && success.state == stateUnknown {
		return latest, nil
	}

	if success != nil {
		latest = success.started
	}

	if d.debian {
		return latest, nil
	}

	updated, err := historycmd.LastUpdate(d.root)
	if err != nil {
		return time.Time{}, err
	}

	// What emerge did for a run counts as the run ended.
	ofRun := slices.ContainsFunc(runs, func(run runRecord) bool {
		return run.command == updateCommand && run.state != stateRunning && !updated.Before(run.started) &&
			!updated.After(run.ended())
	})
	if ofRun || updated.Before(latest) {
		return latest, nil
	}

	return updated, nil
}

// treeMetrics tell how old the repositories are: nothing where nothing dates them, or without the tree that holds
// them.
func (d *doctor) treeMetrics(ctx context.Context) reading {
	synced, err := d.treeTime(ctx)
	if err != nil || synced.IsZero() {
		return reading{metrics: nil, err: err}
	}

	return reading{metrics: []metric{single("glus_tree_timestamp_seconds",
		"When the main Gentoo repository was synced, or the newest package list of apt was published.",
		float64(synced.Unix()))}, err: nil}
}

func (d *doctor) treeTime(ctx context.Context) (time.Time, error) {
	if d.debian {
		return listsTime(d.root)
	}

	d.findTree(ctx)

	switch {
	case d.away != "":
		return time.Time{}, nil
	case d.main == nil:
		return time.Time{}, errors.New(d.mainProblem) //nolint:err113 // Displayed, not matched.
	}

	stamp := path.Join(d.main.Location, timestampFile)

	content, err := d.root.ReadFile(stamp)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}

	if err != nil {
		return time.Time{}, err
	}

	synced, err := syncTime(content)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", stamp, err)
	}

	return synced, nil
}
