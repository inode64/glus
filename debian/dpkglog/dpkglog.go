// Package dpkglog reads dpkg.log, where dpkg records each package that it installs, upgrades, removes or purges, and
// each state that the package goes through.
package dpkglog

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/debian/dpkg"

	"github.com/inode64/glus/fsroot"
)

// Kind is what an action did.
type Kind string

const (
	// Install installs a package that was not, or of which only the configuration files were left.
	Install Kind = "install"
	// Upgrade replaces the installed version of a package, by another or by the same one again.
	Upgrade Kind = "upgrade"
	// Remove removes a package and keeps its configuration files.
	Remove Kind = "remove"
	// Purge removes a package and its configuration files.
	Purge Kind = "purge"
)

// LogFile is where dpkg logs. logrotate keeps the older logs beside it as dpkg.log.1, dpkg.log.2.gz and so on, or
// with dateext as dpkg.log-20261201 and dpkg.log-20261101.gz.
const LogFile = "/var/log/dpkg.log"

const (
	// timeLayout is that of the time that starts each line, in the local time of the system.
	timeLayout = "2006-01-02 15:04:05"
	// maxLine bounds a line of the log.
	maxLine = 1 << 20
	// none is how dpkg writes a version that there is not.
	none = "<none>"
	// actionFields are those of an action after its time: "upgrade libc6:amd64 2.41-12 2.41-13", and of a state:
	// "status installed libc6:amd64 2.41-13".
	actionFields = 4
	// runGap is the longest pause between two lines of one run: apt runs dpkg several times in a row for one
	// upgrade, to unpack and configure the packages in turns, while the runs that an administrator or a timer
	// start come apart.
	runGap = 5 * time.Minute
)

// Action is a package that dpkg installed, upgraded, removed or purged.
type Action struct {
	// When is when it began.
	When time.Time
	// Run is when the run that began it began: a line of the log more than five minutes after the one before it
	// begins a run, and the runs of dpkg that apt starts for one upgrade make one.
	Run  time.Time
	Kind Kind
	// Name is the package, and Architecture its architecture, "all" for one that has none.
	Name         string
	Architecture string
	// Previous is the version that was installed, empty for a new package; Version the one installed, empty for a
	// removal.
	Previous string
	Version  string
}

// Log is what a dpkg.log records.
type Log struct {
	// Actions are those that finished: their package reached the state that they were taking it to. They come in the
	// order they began.
	Actions []Action
	// Unfinished are those whose package had not reached it when another action began on it or the log ended: one
	// that failed, that dpkg is doing, or that it left for dpkg --configure -a.
	Unfinished []Action
}

// reader pairs the actions with the states that end them.
type reader struct {
	location *time.Location
	// run is when the run of the last line began, and seen when that line was written.
	run, seen time.Time
	// pending is the last action begun on each package, as "name:arch", while it has not finished.
	pending  map[string]int
	actions  []Action
	finished []bool
}

// Read reads the actions of a dpkg.log, whose times are in location. The lines that are not understood are left
// out.
func Read(log io.Reader, location *time.Location) (Log, error) {
	state := newReader(location)

	err := state.read(LogFile, log)
	if err != nil {
		return Log{Actions: nil, Unfinished: nil}, err
	}

	return state.log(), nil
}

// ReadFile reads the log name of root, compressed with gzip when its name ends in ".gz", whose times are in
// location.
func ReadFile(root *fsroot.Root, name string, location *time.Location) (Log, error) {
	return readFiles(root, []string{name}, location)
}

// ReadAll reads LogFile of root and the older logs that logrotate kept beside it, compressed with gzip or not, from
// the oldest.
func ReadAll(root *fsroot.Root, location *time.Location) (Log, error) {
	names, err := logs(root)
	if err != nil {
		return Log{Actions: nil, Unfinished: nil}, err
	}

	return readFiles(root, names, location)
}

// readFiles reads the logs names of root in their order, as one log.
func readFiles(root *fsroot.Root, names []string, location *time.Location) (Log, error) {
	state := newReader(location)

	for _, name := range names {
		err := state.readFile(root, name)
		if err != nil {
			return Log{Actions: nil, Unfinished: nil}, err
		}
	}

	return state.log(), nil
}

// rotation is a log of dpkg that logrotate kept, by the number or the date that it named it after.
type rotation struct {
	name, date string
	age        int
}

// logs are the paths of the logs of dpkg in root, from the oldest. The logs that logrotate numbered come before
// those that it named after their date: a host that turned dateext on keeps the numbered ones, which it no longer
// rotates.
func logs(root *fsroot.Root) ([]string, error) {
	entries, err := root.ReadDir(path.Dir(LogFile))
	if err != nil {
		return nil, fmt.Errorf("list the logs of dpkg: %w", err)
	}

	base := path.Base(LogFile)

	var (
		rotations []rotation
		current   bool
	)

	for _, entry := range entries {
		name := entry.Name()
		if name == base {
			current = true

			continue
		}

		if !entry.Type().IsRegular() || !strings.HasPrefix(name, base) {
			continue
		}

		suffix := strings.TrimSuffix(strings.TrimPrefix(name, base), ".gz")
		number, numbered := strings.CutPrefix(suffix, ".")
		age, err := strconv.Atoi(number)
		date, dated := strings.CutPrefix(suffix, "-")

		switch {
		case numbered && err == nil && age > 0:
			rotations = append(rotations, rotation{name: name, date: "", age: age})
		case dated && date != "" && strings.Trim(date, "0123456789") == "":
			rotations = append(rotations, rotation{name: name, date: date, age: 0})
		}
	}

	slices.SortFunc(rotations, func(a, b rotation) int {
		return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(b.age, a.age))
	})

	names := make([]string, 0, len(rotations)+1)
	for _, rotated := range rotations {
		names = append(names, path.Join(path.Dir(LogFile), rotated.name))
	}

	if current {
		names = append(names, LogFile)
	}

	return names, nil
}

func newReader(location *time.Location) *reader {
	return &reader{
		location: location, run: time.Time{}, seen: time.Time{}, pending: map[string]int{}, actions: nil,
		finished: nil,
	}
}

// readFile reads the log name of root, which gzip compressed when its name ends in ".gz".
func (r *reader) readFile(root *fsroot.Root, name string) (err error) {
	file, err := root.Open(name)
	if err != nil {
		return fmt.Errorf("read the log of dpkg: %w", err)
	}

	defer func() { err = errors.Join(err, file.Close()) }()

	if !strings.HasSuffix(name, ".gz") {
		return r.read(name, file)
	}

	uncompressed, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	return errors.Join(r.read(name, uncompressed), uncompressed.Close())
}

// read reads the log name from log.
func (r *reader) read(name string, log io.Reader) error {
	scanner := bufio.NewScanner(log)
	scanner.Buffer(nil, maxLine)

	for scanner.Scan() {
		r.line(scanner.Text())
	}

	err := scanner.Err()
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	return nil
}

func (r *reader) line(line string) {
	date, rest, _ := strings.Cut(line, " ")
	clock, rest, _ := strings.Cut(rest, " ")

	when, err := time.ParseInLocation(timeLayout, date+" "+clock, r.location)
	if err != nil {
		return
	}

	if r.seen.IsZero() || when.Sub(r.seen) > runGap {
		r.run = when
	}

	r.seen = when

	fields := strings.Fields(rest)
	if len(fields) != actionFields {
		return
	}

	switch kind := Kind(fields[0]); kind {
	case Install, Upgrade, Remove, Purge:
		if !strings.HasPrefix(fields[1], ":") {
			r.begin(when, kind, fields[1], fields[2], fields[3])
		}
	default:
		if fields[0] == "status" {
			r.reached(fields[1], fields[2], fields[3])
		}
	}
}

// begin records an action on pkg, "name:arch". An action that was pending on it did not finish.
func (r *reader) begin(when time.Time, kind Kind, pkg, previous, version string) {
	name, architecture, _ := strings.Cut(pkg, ":")
	r.actions = append(r.actions, Action{
		When: when, Run: r.run, Kind: kind, Name: name, Architecture: architecture,
		Previous: strings.TrimPrefix(previous, none), Version: strings.TrimPrefix(version, none),
	})
	r.finished = append(r.finished, false)
	r.pending[pkg] = len(r.actions) - 1
}

// reached records that pkg is in state, at version: it finishes the action pending on it that took it there.
func (r *reader) reached(state, pkg, version string) {
	index, found := r.pending[pkg]
	if !found {
		return
	}

	action := r.actions[index]

	switch action.Kind {
	case Install, Upgrade:
		// A package that triggers wait for has been configured.
		found = version == action.Version &&
			(state == dpkg.Installed || state == dpkg.TriggersPending || state == dpkg.TriggersAwaited)
	case Remove:
		found = state == dpkg.ConfigFiles || state == dpkg.NotInstalled
	case Purge:
		found = state == dpkg.NotInstalled
	}

	if found {
		r.finished[index] = true
		delete(r.pending, pkg)
	}
}

func (r *reader) log() Log {
	log := Log{Actions: nil, Unfinished: nil}

	for index, action := range r.actions {
		if r.finished[index] {
			log.Actions = append(log.Actions, action)
		} else {
			log.Unfinished = append(log.Unfinished, action)
		}
	}

	return log
}
