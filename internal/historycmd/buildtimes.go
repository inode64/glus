package historycmd

import (
	"fmt"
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
)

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
// key asks for it. It returns what tells, after the count of the choices in the action on the header, how long they
// take, as ", about 1h40m0s", or nothing while the column is hidden.
func AddBuildTimes(list *tui.Picker, dir string, versions []string) func() string {
	column := &buildTimes{list: list, dir: dir, versions: versions, rows: nil, times: nil, shown: false}

	list.MoreKeys = timesKey + ": build time"
	list.Keys = func(key string) {
		if key == timesKey {
			column.toggle()
		}
	}

	return column.total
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
		err := b.read()
		if err != nil {
			b.list.Status = "no build times: " + err.Error()

			return
		}
	}

	width := 0
	for _, item := range b.times {
		width = max(width, utf8.RuneCountInString(item.text))
	}

	b.rows = make([]string, 0, len(b.list.Choices))

	for index, item := range b.times {
		choice := &b.list.Choices[index]
		b.rows = append(b.rows, choice.Row)
		choice.Row = fmt.Sprintf("%*s  %s", width, item.text, choice.Row)
	}

	b.shown, b.list.Status = true, "build time: the median of the last builds of each package in the emerge log"
}

// read estimates the times from the emerge log.
func (b *buildTimes) read() error {
	root, err := fsroot.New(b.dir)
	if err != nil {
		return err
	}

	log, err := read(root, "", time.Time{})
	if err != nil {
		return err
	}

	b.times = timesOf(log.Actions, b.versions)

	return nil
}

// total tells how long the choices in the action take, one after another, while the column shows.
func (b *buildTimes) total() string {
	if !b.shown {
		return ""
	}

	var took time.Duration

	bound := "about "
	// A package may have several rows, such as one for each of its advisories, and emerge builds it once.
	counted := map[string]bool{}

	for _, index := range b.list.Chosen() {
		name := b.list.Choices[index].Name
		if counted[name] {
			continue
		}

		counted[name] = true
		took += b.times[index].took

		if !b.times[index].known {
			bound = "at least "
		}
	}

	if took == 0 {
		return ""
	}

	return ", " + bound + took.String()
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
		how, wanted.build = "binary ", fromBinary
		predicted = predict(merges, wanted)
	}

	if predicted.missing != "" {
		return buildTime{text: unknownTime, took: 0, known: false}
	}

	took := predicted.estimate.typical

	return buildTime{text: how + took.String(), took: took, known: true}
}
