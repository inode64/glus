// Package emergelog reads emerge.log, where emerge records when each package version began and finished merging
// or unmerging, as qlop of portage-utils does.
package emergelog

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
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
// and those of the versions that merges replace with two; qlop tells them apart the same way.
const (
	mergeStart     = "  >>> emerge ("
	mergeEnd       = "  ::: completed emerge ("
	emergeRun      = "  *** emerge "
	unmergeStart   = " === Unmerging... ("
	autocleanStart = "  === Unmerging... ("
	unmergeEnd     = "  >>> unmerge success: "
)

// Action is a merge or an unmerge that finished.
type Action struct {
	// Started is when it began, and Run when the emerge run that did it began.
	Started time.Time
	Run     time.Time
	Kind    Kind
	CPV     atom.CPV
	Elapsed time.Duration
}

// started is an action that began and has not finished yet.
type started struct {
	cpv     atom.CPV
	at, run int64
}

// reader pairs the lines that begin actions with those that end them.
type reader struct {
	// merges are the merges that began, by the text that their end repeats: "emerge (1 of 2) cat/pkg-1 to /". Each
	// end finishes the last that began, as in qlop.
	merges map[string][]started
	// unmerges are the unmerges that began, by version, with their kind.
	unmerges map[string][]startedUnmerge
	// versions are the versions read so far: the log names each many times, and parsing them is most of the work.
	versions map[string]atom.CPV
	actions  []Action
	run      int64
}

type startedUnmerge struct {
	kind  Kind
	begun started
}

// Read reads the actions of an emerge.log in the order they finished. A merge or an unmerge that began and never
// finished, as a build that failed, is left out; so is one that the log ends before it begins, as when the clock
// went back, and the lines that are not understood. Unlike qlop, the lines after the clock went back are read.
func Read(log io.Reader) ([]Action, error) {
	state := reader{
		merges: map[string][]started{}, unmerges: map[string][]startedUnmerge{}, versions: map[string]atom.CPV{},
		actions: nil, run: 0,
	}

	scanner := bufio.NewScanner(log)
	scanner.Buffer(make([]byte, 0, firstBuffer), maxLine)

	for scanner.Scan() {
		state.line(scanner.Bytes())
	}

	err := scanner.Err()
	if err != nil {
		return nil, fmt.Errorf("read emerge.log: %w", err)
	}

	return state.actions, nil
}

func (r *reader) line(line []byte) {
	field, text, found := bytes.Cut(line, []byte(":"))
	if !found {
		return
	}

	switch {
	case bytes.HasPrefix(text, []byte(mergeStart)), bytes.HasPrefix(text, []byte(mergeEnd)),
		bytes.HasPrefix(text, []byte(emergeRun)), bytes.HasPrefix(text, []byte(unmergeStart)),
		bytes.HasPrefix(text, []byte(autocleanStart)), bytes.HasPrefix(text, []byte(unmergeEnd)):
	default:
		return
	}

	stamp, err := strconv.Atoi(string(field))
	if err != nil {
		return
	}

	when := int64(stamp)

	switch {
	case bytes.HasPrefix(text, []byte(emergeRun)):
		r.run = when
	case bytes.HasPrefix(text, []byte(mergeStart)):
		r.beginMerge(when, string(text[len("  >>> "):]))
	case bytes.HasPrefix(text, []byte(mergeEnd)):
		r.endMerge(when, string(text[len("  ::: completed "):]))
	case bytes.HasPrefix(text, []byte(unmergeStart)):
		r.beginUnmerge(when, Unmerge, text[len(unmergeStart):])
	case bytes.HasPrefix(text, []byte(autocleanStart)):
		r.beginUnmerge(when, Autoclean, text[len(autocleanStart):])
	default:
		r.endUnmerge(when, string(text[len(unmergeEnd):]))
	}
}

// beginMerge records the merge that key, "emerge (1 of 2) cat/pkg-1 to /", begins.
func (r *reader) beginMerge(when int64, key string) {
	_, rest, found := strings.Cut(key, ") ")
	if !found {
		return
	}

	name, _, _ := strings.Cut(rest, " ")

	cpv, parsed := r.version(name)
	if !parsed {
		return
	}

	r.merges[key] = append(r.merges[key], started{at: when, run: r.run, cpv: cpv})
}

func (r *reader) endMerge(when int64, key string) {
	pending := r.merges[key]
	if len(pending) == 0 {
		return
	}

	last := pending[len(pending)-1]
	r.merges[key] = pending[:len(pending)-1]
	r.finish(Merge, last, when)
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

	r.unmerges[key] = append(
		r.unmerges[key],
		startedUnmerge{kind: kind, begun: started{at: when, run: r.run, cpv: cpv}},
	)
}

func (r *reader) endUnmerge(when int64, name string) {
	pending := r.unmerges[name]
	if len(pending) == 0 {
		return
	}

	last := pending[len(pending)-1]
	r.unmerges[name] = pending[:len(pending)-1]
	r.finish(last.kind, last.begun, when)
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

func (r *reader) finish(kind Kind, begun started, end int64) {
	// The clock went back while it ran, or the time is beyond what a Duration holds: how long it took is unknown.
	elapsed := end - begun.at
	if elapsed < 0 || elapsed > math.MaxInt64/int64(time.Second) {
		return
	}

	r.actions = append(r.actions, Action{
		Started: time.Unix(begun.at, 0), Run: time.Unix(begun.run, 0), Kind: kind, CPV: begun.cpv,
		Elapsed: time.Duration(elapsed) * time.Second,
	})
}
