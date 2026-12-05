package lostfilescmd

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/lostfiles"
)

// systemActions delete and exclude for real, within the scanned tree.
type systemActions struct {
	scanner *lostfiles.Scanner
	root    *fsroot.Root
}

func (a systemActions) remove(ctx context.Context, event lostfiles.Event) error {
	return a.scanner.Remove(ctx, event.Path, event.Info)
}

func (a systemActions) exclude(pattern string) (bool, error) {
	return addExclusion(a.root, pattern)
}

// packages are those that --explain names as recording dir.
func (a systemActions) packages(ctx context.Context, dir string) ([]string, error) {
	explanation, err := a.scanner.Explain(ctx, dir)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(explanation.Owners))
	for _, owner := range explanation.Owners {
		names = append(names, owner.Package.CPV.String())
	}

	return names, nil
}

// browse scans, then lists the lost paths on the terminal, where they can be deleted or excluded.
func browse(ctx context.Context, scanner *lostfiles.Scanner, root *fsroot.Root, opts *options, stderr io.Writer,
	actions actions,
) int {
	// The terminal is checked before the scan, which may take minutes.
	term, err := opts.console()
	if err != nil {
		return fail(stderr, fmt.Errorf("--interactive %w", err), cli.ExitUsage)
	}

	list, summary, err := collect(ctx, scanner, root, opts, stderr)
	if err != nil {
		return failClosing(stderr, err, term)
	}

	list.actions = actions
	if len(summary.Incomplete) > 0 {
		list.status = "incomplete scan: " + strings.Join(summary.Incomplete, "; ")
	}

	err = term.Start()
	if err == nil {
		err = tui.Run(ctx, list, term)
	}

	closeErr := term.Close()
	if err != nil || closeErr != nil {
		return fail(stderr, cmp.Or(err, closeErr), cli.ExitIncomplete)
	}

	text := fmt.Sprintf("deleted %d paths (%s), excluded %d, %d lost paths left", list.removed, cli.Human(list.freed),
		list.excluded, len(list.items))
	if cli.Write(stderr, "glus lostfiles: "+text+"\n", cli.ExitOK) != cli.ExitOK {
		return cli.ExitIncomplete
	}

	switch {
	case len(summary.Incomplete) > 0:
		return cli.ExitIncomplete
	case len(list.items) > 0:
		return cli.ExitFound
	default:
		return cli.ExitOK
	}
}

// collect scans into a list. What is not a lost path goes to standard error, as in a plain scan.
func collect(ctx context.Context, scanner *lostfiles.Scanner, root *fsroot.Root, opts *options, stderr io.Writer,
) (*browser, lostfiles.Summary, error) {
	names := tui.ReadOwners(root)
	notes := &output{now: time.Now(), out: bufio.NewWriter(io.Discard), stderr: stderr, opts: opts, mu: sync.Mutex{}}
	// The scan sends the paths in path order, the first order of the list.
	list := &browser{
		now:        notes.now,
		actions:    nil,
		pending:    nil,
		packages:   nil,
		root:       opts.root,
		confirm:    opts.confirmsDeletion(),
		status:     "",
		items:      nil,
		cursor:     0,
		offset:     0,
		removed:    0,
		excluded:   0,
		freed:      0,
		sortBy:     byPath,
		descending: false,
	}

	summary, err := scanner.Scan(ctx, opts.paths, func(event lostfiles.Event) error {
		if event.Kind != lostfiles.EventLost {
			return notes.event(event)
		}

		list.items = append(list.items, item{owner: names.Of(event.Info), event: event})

		return nil
	})

	return list, summary, err
}

// failClosing reports an error after giving the terminal back.
func failClosing(stderr io.Writer, err error, term tui.Console) int {
	return fail(stderr, cmp.Or(err, term.Close()), cli.ExitIncomplete)
}
