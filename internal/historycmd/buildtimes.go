package historycmd

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/emergelog"
)

const (
	// timesKey shows and hides the column of the build times.
	timesKey = "t"
	// unknownTime is what the column tells of a package that never merged.
	unknownTime = "unknown"
	// binaryTime goes before the time of a merge from a binary package, which built nothing.
	binaryTime = "binary "
)

// ErrTimesJSON refuses the build times in JSON, whose documents have no field for them.
var ErrTimesJSON = errors.New("-t and --json do not go together")

// buildTime is how long building a package is expected to take.
type buildTime struct {
	// text is what the column tells: the time, that it is unknown, or nothing for a choice that builds nothing.
	text  string
	took  time.Duration
	known bool
}

// buildTimes is the column of a list with how long building each choice takes.
type buildTimes struct {
	list *tui.Picker
	dir  string
	// versions are what emerge would build of each choice, and rows the rows of the list without the column.
	versions []string
	rows     []string
	// times are those of versions, once the log is read.
	times []buildTime
	shown bool
}

// AddBuildTimes gives list the key t, which shows and hides a column with how long building each choice takes, by the
// merges that the emerge log of the system at dir keeps. versions are what emerge would build of each choice, such as
// "sys-devel/gcc-14.3.0", or empty for one that it does not build. The log, which may be large, is not read before the
// key asks for it, unless the list opens with the column shown. It returns what tells, after the count of the choices
// in the action on the header, how long they take, as ", about 1h40m0s", or nothing while the column is hidden.
func AddBuildTimes(list *tui.Picker, dir string, versions []string, shown bool) func() string {
	column := &buildTimes{list: list, dir: dir, versions: versions, rows: nil, times: nil, shown: false}

	list.MoreKeys = timesKey + ": build time"
	list.Keys = func(key string) {
		if key == timesKey {
			column.toggle()
		}
	}

	if shown {
		column.toggle()
	}

	return column.total
}

// BuildTimes tells the same of versions to a command that writes them. Each cell goes before what it writes of a
// version, two spaces included, all of the same width. The total is how long versions take one after another, each of
// names once, such as "about 1h40m0s": empty when no time is known, and why when the log cannot be read, which leaves
// the cells empty.
func BuildTimes(dir string, names, versions []string) ([]string, string) {
	if strings.Join(versions, "") == "" {
		return make([]string, len(versions)), ""
	}

	times, err := readTimes(dir, versions)
	if err != nil {
		return make([]string, len(versions)), unknownTime + ": " + err.Error()
	}

	return cells(times), totalOf(names, times)
}

// toggle shows the column, or hides it.
func (b *buildTimes) toggle() {
	if b.shown {
		for index, row := range b.rows {
			b.list.Choices[index].Row = row
		}

		b.shown, b.list.Status = false, ""

		return
	}

	if b.times == nil {
		times, err := readTimes(b.dir, b.versions)
		if err != nil {
			b.list.Status = "no build times: " + err.Error()

			return
		}

		b.times = times
	}

	b.rows = make([]string, 0, len(b.list.Choices))

	for index, cell := range cells(b.times) {
		choice := &b.list.Choices[index]
		b.rows = append(b.rows, choice.Row)
		choice.Row = cell + choice.Row
	}

	b.shown, b.list.Status = true, "build time: the median of the last builds of each package in the emerge log"
}

// total tells how long the choices in the action take, one after another, while the column shows.
func (b *buildTimes) total() string {
	if !b.shown {
		return ""
	}

	chosen := b.list.Chosen()
	names := make([]string, 0, len(chosen))
	times := make([]buildTime, 0, len(chosen))

	for _, index := range chosen {
		names = append(names, b.list.Choices[index].Name)
		times = append(times, b.times[index])
	}

	total := totalOf(names, times)
	if total == "" {
		return ""
	}

	return ", " + total
}

// readTimes estimates how long building each of versions takes from the emerge log of the system at dir.
func readTimes(dir string, versions []string) ([]buildTime, error) {
	root, err := fsroot.New(dir)
	if err != nil {
		return nil, err
	}

	log, err := read(root, "", time.Time{})
	if err != nil {
		return nil, err
	}

	return timesOf(log.Actions, versions), nil
}

// cells are the texts of times aligned to the right, with the two spaces that separate the column.
func cells(times []buildTime) []string {
	width := 0
	for _, item := range times {
		width = max(width, utf8.RuneCountInString(item.text))
	}

	aligned := make([]string, 0, len(times))
	for _, item := range times {
		aligned = append(aligned, fmt.Sprintf("%*s  ", width, item.text))
	}

	return aligned
}

// totalOf tells how long times take one after another, each of names once, or nothing when none is known.
func totalOf(names []string, times []buildTime) string {
	var took time.Duration

	bound := "about "
	// A package may have several rows, such as one for each of its advisories, and emerge builds it once.
	counted := map[string]bool{}

	for index, item := range times {
		if counted[names[index]] || item.text == "" {
			continue
		}

		counted[names[index]] = true
		took += item.took

		if !item.known {
			bound = "at least "
		}
	}

	if took == 0 {
		return ""
	}

	return bound + took.String()
}

// timesOf are how long building each of versions takes, by actions.
func timesOf(actions []emergelog.Action, versions []string) []buildTime {
	targets := make([]target, 0, len(versions))

	for _, version := range versions {
		wanted := target{}

		cpv, err := atom.ParseCPV(version)
		if err == nil {
			wanted, _ = mergeOf(cpv, fromEbuild)
		}

		targets = append(targets, wanted)
	}

	merges := mergesOf(actions, targets)
	times := make([]buildTime, 0, len(versions))

	for index, wanted := range targets {
		if versions[index] == "" {
			times = append(times, buildTime{text: "", took: 0, known: false})

			continue
		}

		times = append(times, timeOf(merges[wanted.dep.CP()], wanted))
	}

	return times
}

// timeOf is how long building wanted takes, by merges, those of its package. One that only merged from its binary
// package tells how long that took, and says so.
func timeOf(merges []emergelog.Action, wanted target) buildTime {
	how := ""
	predicted := predict(merges, wanted)

	if predicted.missing != "" {
		how, wanted.build = binaryTime, fromBinary
		predicted = predict(merges, wanted)
	}

	if predicted.missing != "" {
		return buildTime{text: unknownTime, took: 0, known: false}
	}

	took := predicted.estimate.typical

	return buildTime{text: how + took.String(), took: took, known: true}
}
