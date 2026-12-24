package lostfilescmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/pkgdb"
)

var errLinkGone = errors.New("link already absent")

// systemActions delete and exclude for real, within the scanned tree.
type systemActions struct {
	scanner *lostfiles.Scanner
	root    *fsroot.Root
}

func (a systemActions) remove(ctx context.Context, event lostfiles.Event) ([]string, error) {
	// Readlink succeeds for a dangling link. Only a missing link itself makes a list entry obsolete.
	if event.Target != "" {
		target, err := a.root.Readlink(event.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errLinkGone
		}

		if err != nil || target != event.Target {
			return nil, fmt.Errorf("%s: %w", event.Path, lostfiles.ErrChanged)
		}
	}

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
		names = append(names, owner.Package.String())
	}

	return names, nil
}

// read reads the file of event. It follows no link and waits on no FIFO put in its place, and reads nothing from
// another file than the one the scan saw, or from one written since.
func (a systemActions) read(event lostfiles.Event) ([]byte, error) {
	file, err := os.OpenFile(a.root.Host(event.Path), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", event.Path, err)
	}

	content, err := readSame(file, event.Info)

	err = errors.Join(err, file.Close())
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", event.Path, err)
	}

	return content, nil
}

// readSame reads file when it is the regular file seen as info, not written since.
func readSame(file *os.File, info fs.FileInfo) ([]byte, error) {
	current, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}

	if !sameFile(current, info) {
		return nil, lostfiles.ErrChanged
	}

	content, err := io.ReadAll(io.LimitReader(file, current.Size()))
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	return content, nil
}

// write replaces the file of event with content, with its mode, owner and group, when it is still the file of event.
func (a systemActions) write(event lostfiles.Event, content []byte) (fs.FileInfo, error) {
	name := a.root.Host(event.Path)

	current, err := os.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("write %s: %w", event.Path, err)
	}

	if !sameFile(current, event.Info) {
		return nil, fmt.Errorf("%s: %w", event.Path, lostfiles.ErrChanged)
	}

	err = atomicfile.Write(name, content, current)
	if err != nil {
		return nil, err
	}

	info, err := os.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("write %s: %w", event.Path, err)
	}

	return info, nil
}

// sameFile tells whether current is the regular file seen as info, not written since: a file system may give a new
// file the inode of one removed a moment before, so the size and the time of the last write count too.
func sameFile(current, info fs.FileInfo) bool {
	return os.SameFile(current, info) && current.Mode().IsRegular() && current.Size() == info.Size() &&
		current.ModTime().Equal(info.ModTime())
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

	err = tui.Session(ctx, list, term)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	text := fmt.Sprintf("deleted %s (%s), excluded %d, %s left", cli.Plural(list.removed, "path", "paths"),
		cli.Human(list.freed), list.excluded, cli.Plural(len(list.items), "lost path", "lost paths"))
	if cli.Write(stderr, command+": "+text+"\n", cli.ExitOK) != cli.ExitOK {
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
	notes := &output{
		now: time.Now(), out: bufio.NewWriter(io.Discard), encoder: nil, stderr: stderr, opts: opts, mu: sync.Mutex{},
	}
	// The scan sends the paths in path order, the first order of the list.
	list := &browser{
		now:        notes.now,
		actions:    nil,
		pending:    nil,
		page:       nil,
		editor:     nil,
		root:       opts.root,
		settings:   opts.settings.file,
		confirm:    opts.confirmsDeletion(),
		status:     "",
		items:      nil,
		cursor:     0,
		anchor:     -1,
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

		target := event.Target
		if target != "" {
			target = pkgdb.LinkTarget(root, event.Path, target)
		}

		list.items = append(list.items, item{owner: names.Of(event.Info), target: target, event: event})

		return nil
	})

	return list, summary, err
}

// failClosing reports an error after giving the terminal back.
func failClosing(stderr io.Writer, err error, term tui.Console) int {
	return fail(stderr, cmp.Or(err, term.Close()), cli.ExitIncomplete)
}
