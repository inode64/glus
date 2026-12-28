package historycmd

import (
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/emergelog"
)

// Merge is a merge that emerge lists.
type Merge struct {
	// Package is the version to merge, as cat/pkg-1.2, and Slot the slot it goes to, as cat/pkg:0, an atom for emerge.
	Package string
	Slot    string
	// Shown is how emerge shows what the merge is, as "[ebuild     U  ]".
	Shown string
	// Running tells how long it has been running and how long is left, or is empty for a merge that has not begun.
	Running string
	// Time is how long it is expected to take, or has left, when Known: when the emerge log keeps a merge like it.
	Time  time.Duration
	Known bool
}

// Queue are the merges that listed, the output of emerge, lists, in its order, with how long each is expected to take
// by the emerge log of root.
func Queue(root *fsroot.Root, listed io.Reader) ([]Merge, error) {
	log, err := read(root, "", time.Time{})
	// A system without the log merged nothing yet, and tells no times.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	targets, err := readPretend(listed)
	if err != nil {
		return nil, err
	}

	return queueOf(log.Actions, targets), nil
}

// queueOf are targets with how long each is expected to take, from actions.
func queueOf(actions []emergelog.Action, targets []target) []Merge {
	merges := mergesOf(actions, targets)
	queue := make([]Merge, 0, len(targets))

	for _, wanted := range targets {
		name := wanted.dep.CP()
		predicted := predict(merges[name], wanted)
		queue = append(queue, Merge{
			Package: wanted.label, Slot: name + ":" + wanted.slot, Shown: wanted.shown, Running: "",
			Time: predicted.estimate.typical, Known: predicted.missing == "",
		})
	}

	return queue
}

// Total is how long queue is expected to take.
func Total(queue []Merge) Forecast {
	total := Forecast{Total: 0, Known: 0, Packages: len(queue)}

	for _, merge := range queue {
		if merge.Known {
			total.Total += merge.Time
			total.Known++
		}
	}

	return total
}
