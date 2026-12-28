// Package emergelog reads emerge.log, where emerge records when each package version began and finished merging
// or unmerging, as qlop of portage-utils does.
package emergelog

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/portage/atom"
)

// Kind is what an action did.
type Kind string

const (
	// Merge installs a package version, built or binary.
	Merge Kind = "merge"
	// Unmerge removes a package version on request, as emerge --unmerge and --depclean do.
	Unmerge Kind = "unmerge"
	// Autoclean removes the version that a merge replaced.
	Autoclean Kind = "autoclean"
)

const (
	// maxLine bounds a line of the log: the line that records the arguments of emerge can be long.
	maxLine = 16 << 20
	// firstBuffer fits the usual lines.
	firstBuffer = 64 << 10
)

// The forms of the lines, after the time and its colon. Portage logs explicit unmerges with one space before "===",
// and those of the versions that merges replace with two; qlop tells them apart the same way. Each phase of a merge
// has its line, such as "=== (1 of 2) Compiling/Merging (cat/pkg-1::/path)"; that of a binary package is
// "Merging Binary", after "--- (1 of 2) Fetching Binary" when emerge fetches it first, which may take long.
const (
	mergeStart     = "  >>> emerge ("
	mergeEnd       = "  ::: completed emerge ("
	mergePhase     = "  === ("
	fetchPhase     = "  --- ("
	installPhase   = "Merging ("
	binaryPhase    = "Merging Binary ("
	fetchBinary    = "Fetching Binary ("
	emergeRun      = "  *** emerge "
	runSuccess     = "  *** exiting successfully."
	runEnd         = "  *** terminating."
	unmergeStart   = " === Unmerging... ("
	autocleanStart = "  === Unmerging... ("
	unmergeEnd     = "  >>> unmerge success: "
)

// Action is a merge or an unmerge.
type Action struct {
	// Started is when it began, and Run when the emerge run that did it began.
	Started time.Time
	Run     time.Time
	Kind    Kind
	CPV     atom.CPV
	// Previous lists the versions this merge successfully autocleaned, separated by commas. An empty value
	// means no replacement was recorded; a previous merge alone cannot identify the replaced slot.
	Previous string
	// Step and Total are the position in the emerge batch, or zero when the log does not give one.
	Step  int
	Total int
	// Elapsed is how long it took, and zero for an action that has not finished.
	Elapsed time.Duration
	// Binary is set for a merge of a binary package, and unset for one built from its ebuild and for unmerges.
	Binary bool
}

// Log is what an emerge.log records.
type Log struct {
	// Updated is when the last run that updated world or the system, and ended well, began: the zero time without
	// one. The log does not tell whose end a line is, so that a run that began while another was open is left out.
	Updated time.Time
	// LastRun is when the last run that finished an action began. It is the last in the order of the log: after the
	// clock went back, another one has a later time.
	LastRun time.Time
	// Actions are the merges and unmerges that finished, in the order they finished.
	Actions []Action
	// Unfinished are those that began and have not finished, in the order they began: those that emerge is running,
	// and those of the runs that failed or were killed while another one ran, or without a word. Once every run that
	// began has ended, as each logs "*** terminating.", what they left unfinished is not.
	Unfinished []Action
}

// started is an action that began and has not finished yet.
type started struct {
	kind Kind
	cpv  atom.CPV
	// progress is "(1 of 2) cat/pkg-1", which the lines of the phases of a merge repeat.
	progress string
	previous string
	at, run  int64
	// order counts the actions that began before it, and it.
	order       int
	step, total int
}

// reader pairs the lines that begin actions with those that end them.
type reader struct {
	// merges are the merges that began, by the text that their end repeats: "emerge (1 of 2) cat/pkg-1 to /". Each
	// end finishes the last that began, as in qlop.
	merges map[string][]started
	// mergeKeys indexes the pending merges by package, so each autoclean need not scan years of failed builds.
	mergeKeys map[string][]string
	// unmerges are the unmerges that began, by version, with their kind.
	unmerges map[string][]started
	// versions are the versions read so far: the log names each many times, and parsing them is most of the work.
	versions map[string]atom.CPV
	// binary are the merges, by their progress, that are of binary packages, and installing those that copy their
	// files to the system, the only ones that replace a version.
	binary, installing map[string]bool
	actions            []Action
	run                int64
	// A log that begins within a run ends it at its first termination.
	open, begun int
	// newest is the order of the action that began last of those that finished, and lastRun when its run began.
	newest  int
	lastRun int64
	// runs counts those that began since the last termination, updating is when the only one of them did, if it
	// updates the system, and updated when the last that ended well did.
	runs              int
	updating, updated int64
	// boot is when the system booted, or 0 when that is unknown or past.
	boot int64
}

// Read reads the actions of an emerge.log. A merge or an unmerge that began and never finished, as a build that
// failed, is unfinished; one that the log ends before it begins, as when the clock went back, is left out, and so
// are the lines that are not understood. Unlike qlop, the lines after the clock went back are read.
//
// booted is when the system booted, or the zero time when that is unknown: a run open then ended with the system,
// though it could not log its end, and what it left unfinished never finishes.
func Read(log io.Reader, booted time.Time) (Log, error) {
	state := reader{
		merges: map[string][]started{}, unmerges: map[string][]started{}, versions: map[string]atom.CPV{},
		mergeKeys: map[string][]string{},
		binary:    map[string]bool{}, installing: map[string]bool{}, actions: nil, run: 0, open: 0, begun: 0, boot: 0,
		runs: 0, updating: 0, updated: 0, newest: 0, lastRun: 0,
	}

	if !booted.IsZero() {
		state.boot = booted.Unix()
	}

	scanner := bufio.NewScanner(log)
	scanner.Buffer(make([]byte, 0, firstBuffer), maxLine)

	for scanner.Scan() {
		state.line(scanner.Bytes())
	}

	err := scanner.Err()
	if err != nil {
		return Log{}, fmt.Errorf("read emerge.log: %w", err)
	}

	// The log ends before the boot: every run open at its end went down with the system.
	state.rebooted(math.MaxInt64)

	result := Log{
		Actions: state.actions, Unfinished: state.unfinished(), Updated: time.Time{},
		LastRun: time.Unix(state.lastRun, 0),
	}
	if state.updated != 0 {
		result.Updated = time.Unix(state.updated, 0)
	}

	return result, nil
}

func (r *reader) line(line []byte) {
	field, text, found := bytes.Cut(line, []byte(":"))
	if !found {
		return
	}

	switch {
	case bytes.HasPrefix(text, []byte(mergeStart)), bytes.HasPrefix(text, []byte(mergeEnd)),
		bytes.HasPrefix(text, []byte(mergePhase)), bytes.HasPrefix(text, []byte(fetchPhase)),
		bytes.HasPrefix(text, []byte(emergeRun)), bytes.HasPrefix(text, []byte(runEnd)),
		bytes.HasPrefix(text, []byte(runSuccess)),
		bytes.HasPrefix(text, []byte(unmergeStart)),
		bytes.HasPrefix(text, []byte(autocleanStart)), bytes.HasPrefix(text, []byte(unmergeEnd)):
	default:
		return
	}

	stamp, err := strconv.Atoi(string(field))
	if err != nil {
		return
	}

	when := int64(stamp)

	r.rebooted(when)

	switch {
	case bytes.HasPrefix(text, []byte(emergeRun)):
		r.run = when
		r.open++
		r.beginRun(when, string(text[len(emergeRun):]))
	case bytes.HasPrefix(text, []byte(runSuccess)):
		r.updated, r.updating = cmp.Or(r.updating, r.updated), 0
	case bytes.HasPrefix(text, []byte(runEnd)):
		r.endRun()
	case bytes.HasPrefix(text, []byte(mergeStart)):
		r.beginMerge(when, string(text[len("  >>> "):]))
	case bytes.HasPrefix(text, []byte(mergeEnd)):
		r.endMerge(when, string(text[len("  ::: completed "):]))
	case bytes.HasPrefix(text, []byte(mergePhase)):
		r.phase(text[len(mergePhase)-1:])
	case bytes.HasPrefix(text, []byte(fetchPhase)):
		r.phase(text[len(fetchPhase)-1:])
	case bytes.HasPrefix(text, []byte(unmergeStart)):
		r.beginUnmerge(when, Unmerge, text[len(unmergeStart):])
	case bytes.HasPrefix(text, []byte(autocleanStart)):
		r.beginUnmerge(when, Autoclean, text[len(autocleanStart):])
	default:
		r.endUnmerge(when, string(text[len(unmergeEnd):]))
	}
}

// beginRun records the run that emerge began with arguments, its options with their long names and its targets.
func (r *reader) beginRun(when int64, arguments string) {
	r.runs++
	r.updating = 0

	if r.runs == 1 && updatesSystem(strings.Fields(arguments)) {
		r.updating = when
	}
}

func (r *reader) endRun() {
	r.runs, r.updating = 0, 0

	r.open = max(r.open-1, 0)
	if r.open == 0 {
		r.settle()
	}
}

// updatesSystem tells whether a run with arguments installs the updates of world or of the system.
func updatesSystem(arguments []string) bool {
	has := func(names ...string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return slices.Contains(arguments, name) })
	}

	return has("--update") && has("world", "@world", "system", "@system") &&
		!has("--fetchonly", "--fetch-all-uri", "--buildpkgonly", "--onlydeps")
}

// rebooted ends the runs that are open once when is past the boot: they went down with the system, without logging
// their end, and would keep every later run from settling.
func (r *reader) rebooted(when int64) {
	if r.boot != 0 && when >= r.boot {
		r.open, r.boot = 0, 0
		r.settle()
	}
}

// Once no run is open, a later completion cannot belong to any of the abandoned actions.
func (r *reader) settle() {
	clear(r.merges)
	clear(r.mergeKeys)
	clear(r.unmerges)
	clear(r.binary)
	clear(r.installing)
	r.run = 0
}

// beginMerge records the merge that key, "emerge (1 of 2) cat/pkg-1 to /", begins.
func (r *reader) beginMerge(when int64, key string) {
	count, rest, found := strings.Cut(key, ") ")
	if !found {
		return
	}

	name, _, _ := strings.Cut(rest, " ")

	cpv, parsed := r.version(name)
	if !parsed {
		return
	}

	// A merge of the same version at the same place of another run, as when the first failed, is told anew.
	progress := strings.TrimPrefix(count, "emerge ") + ") " + name
	delete(r.binary, progress)
	delete(r.installing, progress)

	r.begun++
	step, total := batch(count)

	if len(r.merges[key]) == 0 {
		r.mergeKeys[cpv.CP()] = append(r.mergeKeys[cpv.CP()], key)
	}

	r.merges[key] = append(r.merges[key], started{
		kind: Merge, at: when, run: r.run, cpv: cpv, progress: progress,
		order: r.begun, step: step, total: total, previous: "",
	})
}

func batch(count string) (int, int) {
	position, size, found := strings.Cut(strings.TrimPrefix(count, "emerge ("), " of ")
	if !found {
		return 0, 0
	}

	step, stepErr := strconv.Atoi(position)

	total, totalErr := strconv.Atoi(size)
	if stepErr != nil || totalErr != nil || step <= 0 || total < step {
		return 0, 0
	}

	return step, total
}

// phase records that a merge copies its files, or is of a binary package, from text: "(1 of 2) Merging
// (cat/pkg-1::/path)", "(1 of 2) Merging Binary (cat/pkg-1::/path)" or "(1 of 2) Fetching Binary (cat/pkg-1::/path)".
func (r *reader) phase(text []byte) {
	count, rest, found := bytes.Cut(text, []byte(") "))
	if !found {
		return
	}

	for _, known := range []struct {
		name               string
		binary, installing bool
	}{{installPhase, false, true}, {binaryPhase, true, true}, {fetchBinary, true, false}} {
		described, matched := bytes.CutPrefix(rest, []byte(known.name))
		if !matched {
			continue
		}

		name, _, _ := bytes.Cut(bytes.TrimSuffix(described, []byte(")")), []byte("::"))
		progress := string(count) + ") " + string(name)
		r.binary[progress] = r.binary[progress] || known.binary
		r.installing[progress] = known.installing
	}
}

func takeLast(actions map[string][]started, key string) (started, bool) {
	pending := actions[key]
	if len(pending) == 0 {
		return started{}, false
	}

	last := pending[len(pending)-1]
	if len(pending) == 1 {
		delete(actions, key)
	} else {
		actions[key] = pending[:len(pending)-1]
	}

	return last, true
}

func (r *reader) endMerge(when int64, key string) {
	last, found := takeLast(r.merges, key)
	if !found {
		return
	}

	if len(r.merges[key]) == 0 {
		name := last.cpv.CP()

		r.mergeKeys[name] = slices.DeleteFunc(
			r.mergeKeys[name],
			func(candidate string) bool { return candidate == key },
		)
		if len(r.mergeKeys[name]) == 0 {
			delete(r.mergeKeys, name)
		}
	}

	r.finish(last, when)
}

// beginUnmerge records the unmerge that rest, "cat/pkg-1)", begins.
func (r *reader) beginUnmerge(when int64, kind Kind, rest []byte) {
	name, _, found := bytes.Cut(rest, []byte(")"))
	if !found {
		return
	}

	key := string(name)

	cpv, parsed := r.version(key)
	if !parsed {
		return
	}

	r.begun++
	r.unmerges[key] = append(r.unmerges[key], started{
		kind: kind, at: when, run: r.run, cpv: cpv, progress: "", order: r.begun, step: 0, total: 0, previous: "",
	})
}

func (r *reader) endUnmerge(when int64, name string) {
	if last, found := takeLast(r.unmerges, name); found {
		r.finish(last, when)
	}
}

// version parses name, "cat/pkg-1", once.
func (r *reader) version(name string) (atom.CPV, bool) {
	if cpv, found := r.versions[name]; found {
		return cpv, true
	}

	cpv, err := atom.ParseCPV(name)
	if err != nil {
		return atom.CPV{}, false
	}

	r.versions[name] = cpv

	return cpv, true
}

func (r *reader) finish(begun started, end int64) {
	action := r.action(begun)
	delete(r.binary, begun.progress)
	delete(r.installing, begun.progress)

	// The clock went back while it ran, or the time is beyond what a Duration holds: how long it took is unknown.
	elapsed := end - begun.at
	if elapsed < 0 || elapsed > math.MaxInt64/int64(time.Second) {
		return
	}

	action.Elapsed = time.Duration(elapsed) * time.Second

	r.actions = append(r.actions, action)
	if begun.order > r.newest {
		r.newest, r.lastRun = begun.order, begun.run
	}

	if begun.kind == Autoclean {
		r.replaced(begun)
	}
}

// replaced associates a successful autoclean with its pending merge. Concurrent merges of the same package
// may target different slots or roots: without an unambiguous owner, leave the previous version unknown. The builds
// that failed stay pending, but do not copy their files; an old log does not tell which merges do. A merge that was
// killed while it did stays pending too, which is told by its run being another than that of the removal.
func (r *reader) replaced(removed started) {
	owners := r.owners(removed)

	for _, likely := range []func(*started) bool{
		func(merge *started) bool { return r.installing[merge.progress] && merge.run == removed.run },
		func(merge *started) bool { return r.installing[merge.progress] },
	} {
		if slices.ContainsFunc(owners, likely) {
			owners = slices.DeleteFunc(owners, func(merge *started) bool { return !likely(merge) })

			break
		}
	}

	if len(owners) != 1 {
		return
	}

	if owners[0].previous != "" {
		owners[0].previous += ","
	}

	owners[0].previous += strings.TrimPrefix(removed.cpv.PF(), removed.cpv.Name+"-")
}

// owners are the pending merges of the package of removed that began before it.
func (r *reader) owners(removed started) []*started {
	var owners []*started

	for _, key := range r.mergeKeys[removed.cpv.CP()] {
		pending := r.merges[key]
		if len(pending) == 0 {
			continue
		}

		merge := &pending[len(pending)-1]
		if merge.order <= removed.order && merge.at <= removed.at {
			owners = append(owners, merge)
		}
	}

	return owners
}

// action is the action that begun began, with no time elapsed.
func (r *reader) action(begun started) Action {
	return Action{
		Started: time.Unix(begun.at, 0), Run: time.Unix(begun.run, 0), Kind: begun.kind, CPV: begun.cpv, Elapsed: 0,
		Binary: begun.kind == Merge && r.binary[begun.progress],
		Step:   begun.step, Total: begun.total, Previous: begun.previous,
	}
}

// unfinished are the actions that began and did not finish, of the runs that may not have ended, in the order they
// began.
func (r *reader) unfinished() []Action {
	var pending []started

	for _, group := range []map[string][]started{r.merges, r.unmerges} {
		for _, entries := range group {
			pending = append(pending, entries...)
		}
	}

	// Several actions may begin in the same second, or the clock may go back.
	slices.SortFunc(pending, func(a, b started) int { return cmp.Compare(a.order, b.order) })

	if len(pending) == 0 {
		return nil
	}

	actions := make([]Action, 0, len(pending))

	for _, begun := range pending {
		actions = append(actions, r.action(begun))
	}

	return actions
}
