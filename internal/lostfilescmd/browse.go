package lostfilescmd

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/lostfiles"
)

// Fixed parts of the screen: the header and the column names, the status line and the key line.
const (
	headerLines = 2
	footerLines = 2
	modeWidth   = len("drwxr-xr-x")
	ownerWidth  = 17
	sizeWidth   = 7
	ageWidth    = 4
	keyHelp     = "↑↓ PgUp PgDn Home End: move  d: delete  x X: exclude path, directory  " +
		"n s t o: sort by path, size, date, owner  q: quit"
)

// column is what the list is sorted by.
type column int

const (
	byPath column = iota
	bySize
	byDate
	byOwner
)

// words name the column, then its ascending and its descending order.
func (by column) words() [3]string {
	return [...][3]string{
		byPath:  {"path", "A to Z", "Z to A"},
		bySize:  {"size", "smallest first", "largest first"},
		byDate:  {"date", "oldest first", "newest first"},
		byOwner: {"owner", "A to Z", "Z to A"},
	}[by]
}

// actions change the system from the interactive list.
type actions interface {
	// remove deletes a lost path, after checking that it is still lost.
	remove(ctx context.Context, event lostfiles.Event) error
	// exclude adds a pattern to the settings file, and reports false when it is already there.
	exclude(pattern string) (bool, error)
}

// item is a lost path of the list, with its owner as names.
type item struct {
	owner string
	event lostfiles.Event
}

// question waits for "y" before it runs an action.
type question struct {
	run  func(ctx context.Context) string
	text string
}

// browser is the interactive list: a cursor over the lost paths, their order, and what has been done to them. Ages
// count from now, the time of the scan.
type browser struct {
	now        time.Time
	actions    actions
	pending    *question
	root       string
	status     string
	items      []item
	cursor     int
	offset     int
	removed    int
	excluded   int
	freed      int64
	sortBy     column
	descending bool
}

// Handle acts on a key, calling redraw before a slow action so that the screen says what runs. It reports whether
// the list should close.
func (b *browser) Handle(ctx context.Context, key string, rows int, redraw func()) bool {
	if b.pending != nil {
		pending := b.pending
		b.pending = nil

		if key != "y" && key != "Y" {
			b.status = "cancelled"

			return false
		}

		b.status = "working: " + pending.text

		redraw()

		b.status = pending.run(ctx)

		return false
	}

	switch key {
	case "q", tui.KeyEscape, tui.KeyInterrupt:
		return true
	case "d", tui.KeyDelete:
		b.askRemove()
	case "x":
		b.exclude(ctx, false)
	case "X":
		b.exclude(ctx, true)
	case "n":
		b.order(byPath)
	case "s":
		b.order(bySize)
	case "t":
		b.order(byDate)
	case "o":
		b.order(byOwner)
	default:
		b.move(key, rows)
	}

	return false
}

// View draws the screen, rows lines of at most columns characters.
func (b *browser) View(rows, columns int) []string {
	listRows := max(rows-headerLines-footerLines, 1)

	switch {
	case b.cursor < b.offset:
		b.offset = b.cursor
	case b.cursor >= b.offset+listRows:
		b.offset = b.cursor - listRows + 1
	}

	b.offset = max(min(b.offset, len(b.items)-listRows), 0)

	var total int64
	for _, entry := range b.items {
		total += bytesOf(entry.event)
	}

	header := fmt.Sprintf("glus lostfiles  %d lost paths  %s", len(b.items), human(total))
	if b.removed > 0 || b.excluded > 0 {
		header += fmt.Sprintf("  deleted %d (%s)  excluded %d", b.removed, human(b.freed), b.excluded)
	}

	// The root goes last: a long one is what the width of the terminal cuts, not the counts.
	header += "  root " + b.root

	lines := []string{tui.Reverse + tui.Fit(header, columns) + tui.Plain, tui.Fit(b.columnNames(), columns)}

	for row := range listRows {
		index := b.offset + row

		switch {
		case index >= len(b.items):
			lines = append(lines, "")
		case index == b.cursor:
			text := tui.Fit(b.line(b.items[index]), columns)
			lines = append(lines, tui.Reverse+text+strings.Repeat(" ", columns-utf8.RuneCountInString(text))+tui.Plain)
		default:
			lines = append(lines, tui.Fit(b.line(b.items[index]), columns))
		}
	}

	if len(b.items) == 0 && b.status == "" {
		b.status = "no lost paths left"
	}

	return append(lines, tui.Fit(b.status, columns), tui.Fit(keyHelp, columns))
}

// order sorts the list by a column. The same column again reverses the order; another one starts with the order
// most looked for: the largest and the newest first, paths and owners from A.
func (b *browser) order(chosen column) {
	if chosen == b.sortBy {
		b.descending = !b.descending
	} else {
		b.sortBy, b.descending = chosen, chosen == bySize || chosen == byDate
	}

	b.sort()

	words := chosen.words()
	if b.descending {
		b.status = "sorted by " + words[0] + ", " + words[2]
	} else {
		b.status = "sorted by " + words[0] + ", " + words[1]
	}
}

// sort puts the items in the chosen order, those that tie by path. The cursor stays on its path.
func (b *browser) sort() {
	current := ""
	if selected := b.selected(); selected != nil {
		current = selected.event.Path
	}

	slices.SortFunc(b.items, func(one, other item) int {
		order := compareBy(b.sortBy, one, other)
		if b.descending {
			order = -order
		}

		return cmp.Or(order, comparePaths(one.event.Path, other.event.Path))
	})

	b.cursor = max(slices.IndexFunc(b.items, func(entry item) bool { return entry.event.Path == current }), 0)
}

func (b *browser) move(key string, rows int) {
	page := max(rows-headerLines-footerLines, 1)

	switch key {
	case tui.KeyUp, "k":
		b.cursor--
	case tui.KeyDown, "j":
		b.cursor++
	case tui.KeyPageUp:
		b.cursor -= page
	case tui.KeyPageDown:
		b.cursor += page
	case tui.KeyHome, "g":
		b.cursor = 0
	case tui.KeyEnd, "G":
		b.cursor = len(b.items) - 1
	}

	b.cursor = max(min(b.cursor, len(b.items)-1), 0)
}

// selected is the item under the cursor, or nil when the list is empty.
func (b *browser) selected() *item {
	if len(b.items) == 0 {
		return nil
	}

	return &b.items[b.cursor]
}

func (b *browser) askRemove() {
	current := b.selected()
	if current == nil {
		return
	}

	event := current.event
	what := describeRemoval(event)

	b.pending = &question{
		text: "delete " + displayName(event) + " (" + what + ")",
		run: func(ctx context.Context) string {
			err := b.actions.remove(ctx, event)
			if err != nil {
				return "not deleted: " + err.Error()
			}

			b.removed++
			b.freed += bytesOf(event)
			b.drop(event.Path)

			return "deleted " + displayName(event)
		},
	}
	b.status = tui.Bold + "Delete " + displayName(event) + " (" + what + ")? y/N" + tui.Plain
}

// exclude adds the selected path, or the directory that holds it, to the settings file. The directory affects
// more than one path, so it asks first.
func (b *browser) exclude(ctx context.Context, directory bool) {
	current := b.selected()
	if current == nil {
		return
	}

	name, isDir := current.event.Path, current.event.Type == lostfiles.TypeDir
	if directory {
		name, isDir = path.Dir(name), true
	}

	pattern := literalPattern(name)
	if isDir {
		pattern = strings.TrimSuffix(pattern, "/") + "/"
	}

	run := func(context.Context) string {
		added, err := b.actions.exclude(pattern)

		switch {
		case err != nil:
			return "not excluded: " + err.Error()
		case added:
			b.excluded++
		}

		b.drop(name)

		return "excluded " + cli.Quote(pattern) + " in " + settingsFile
	}

	if !directory {
		b.status = run(ctx)

		return
	}

	b.pending = &question{text: "exclude " + cli.Quote(pattern), run: run}
	b.status = tui.Bold + "Exclude " + cli.Quote(
		pattern,
	) + " and everything below it in " + settingsFile + "? y/N" + tui.Plain
}

// drop takes name and everything below it off the list.
func (b *browser) drop(name string) {
	b.items = slices.DeleteFunc(b.items, func(entry item) bool {
		return entry.event.Path == name || strings.HasPrefix(entry.event.Path, strings.TrimSuffix(name, "/")+"/")
	})
	b.cursor = max(min(b.cursor, len(b.items)-1), 0)
}

// columnNames heads the columns of line, with an arrow on the one the list is sorted by.
func (b *browser) columnNames() string {
	label := func(by column) string {
		name := by.words()[0]

		switch {
		case by != b.sortBy:
			return name
		case b.descending:
			return name + "↓"
		default:
			return name + "↑"
		}
	}

	return fmt.Sprintf("%-*s %-*s %*s %-*s %*s %s", modeWidth, "mode", ownerWidth, label(byOwner), sizeWidth,
		label(bySize), len(dateForm), label(byDate), ageWidth, "age", label(byPath))
}

// line is one lost path: permissions, owner, size, date, age and the path, as ls -l shows them.
func (b *browser) line(entry item) string {
	event := entry.event
	size := "-"

	if event.Dir != nil || event.Type == lostfiles.TypeFile {
		size = human(bytesOf(event))
	}

	modified := modifiedOf(event)
	text := fmt.Sprintf(
		"%s %-*s %*s %s %*s %s",
		tui.LsMode(event.Info.Mode()),
		ownerWidth,
		tui.Fit(entry.owner, ownerWidth),
		sizeWidth,
		size,
		modified.Format(dateForm),
		ageWidth,
		age(b.now.Sub(modified)),
		displayName(event),
	)

	if event.Target != "" {
		text += " -> " + cli.Quote(event.Target)
	}

	if len(event.Hints) > 0 {
		text += "  # " + strings.Join(event.Hints, ", ")
	}

	return text
}

// describeRemoval tells what a deletion removes.
func describeRemoval(event lostfiles.Event) string {
	text := event.Type.String()

	switch {
	case event.Dir != nil:
		text += ", " + strconv.Itoa(event.Dir.Entries) + " entries, " + human(event.Dir.Bytes)
	case event.Type == lostfiles.TypeFile:
		text += ", " + human(event.Info.Size())
	}

	if len(event.OpenBy) > 0 {
		text += ", held open by " + strconv.Itoa(len(event.OpenBy)) + " processes"
	}

	return text
}

func displayName(event lostfiles.Event) string {
	if event.Type == lostfiles.TypeDir {
		return cli.Quote(event.Path + "/")
	}

	return cli.Quote(event.Path)
}

func bytesOf(event lostfiles.Event) int64 {
	switch {
	case event.Dir != nil:
		return event.Dir.Bytes
	case event.Type == lostfiles.TypeFile:
		return event.Info.Size()
	default:
		return 0
	}
}

// compareBy compares two items by a column, from the smallest, the oldest or A.
func compareBy(by column, one, other item) int {
	switch by {
	case bySize:
		return cmp.Compare(bytesOf(one.event), bytesOf(other.event))
	case byDate:
		return modifiedOf(one.event).Compare(modifiedOf(other.event))
	case byOwner:
		return strings.Compare(one.owner, other.owner)
	case byPath:
	}

	return comparePaths(one.event.Path, other.event.Path)
}

// comparePaths orders paths as a walk of the tree lists them: below a directory, its entries come before the names
// that extend its own ("/a/b" before "/a-b"), as if "/" came before any other byte.
func comparePaths(one, other string) int {
	for index := range min(len(one), len(other)) {
		switch {
		case one[index] == other[index]:
			continue
		case one[index] == '/':
			return -1
		case other[index] == '/':
			return 1
		default:
			return cmp.Compare(one[index], other[index])
		}
	}

	return cmp.Compare(len(one), len(other))
}

// literalPattern is the rule pattern that matches name alone: its wildcard characters are escaped.
func literalPattern(name string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(name)
}
