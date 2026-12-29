package lostfilescmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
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
	// The key lines name the keys most used, and ? those of the help page, all of them.
	keyHelp = "?: help  Enter: edit  d: delete  c: stop asking  x X: exclude  q: quit"
	// keyHelpAtOnce warns that d deletes without asking.
	keyHelpAtOnce = "?: help  Enter: edit  d: delete at once  c: ask first  x X: exclude  q: quit"
	packagesHelp  = "↑↓ PgUp PgDn Home End: move  p q Esc: back to the lost paths"
	helpPageHelp  = "↑↓ PgUp PgDn Home End: move  ? q Esc: back to the lost paths"
	refusedHelp   = "↑↓ PgUp PgDn Home End: move  q Esc: back to the lost paths"
	// namedByIdle tells that services that neither run nor start name a deleted path.
	namedByIdle = "named by services that do not run"
	// keyWidth is the width of the key column of the help page.
	keyWidth = 14
	// maxEditBytes is the size of the largest file that Enter edits: the editor holds the whole text.
	maxEditBytes = 1 << 20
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
	// remove deletes a lost path, after checking that it is still lost, and tells what names it in services that
	// neither run nor start.
	remove(ctx context.Context, event lostfiles.Event) ([]string, error)
	// exclude adds a pattern to the settings file, and reports false when it is already there.
	exclude(pattern string) (bool, error)
	// packages are the installed packages that record a directory, a link to it or a path below it.
	packages(ctx context.Context, dir string) ([]string, error)
	// read reads a lost file, when it is still the file of event.
	read(event lostfiles.Event) ([]byte, error)
	// write replaces a lost file with content, when it is still the file of event, and returns what the new one is.
	write(event lostfiles.Event, content []byte) (fs.FileInfo, error)
}

// page is a list shown in place of the lost paths: the packages that use a directory, or the keys.
type page struct {
	header string
	// head names the columns.
	head string
	help string
	// back are the keys that go back to the lost paths, besides q and Escape.
	back   []string
	lines  []string
	offset int
}

// item is a lost path of the list, with its owner as names.
type item struct {
	owner string
	// target is the path that a symbolic link leads to, with the links above it resolved, as those of the scan are.
	target string
	event  lostfiles.Event
}

// idleNames is what names a deleted path in services that neither run nor start.
type idleNames struct {
	path   string
	unused []string
}

// question waits for "y" before it runs an action.
type question struct {
	// run takes the redraw of the key that answers, to show what it does as it goes.
	run  func(ctx context.Context, redraw func()) string
	text string
}

// browser is the interactive list: a cursor over the lost paths, their order, and what has been done to them. Ages
// count from now, the time of the scan.
type browser struct {
	now     time.Time
	actions actions
	pending *question
	page    *page
	editor  *tui.Editor
	root    string
	// settings is the settings file, where x and X exclude paths.
	settings string
	status   string
	items    []item
	cursor   int
	// anchor is the path where a selection with Shift started, or -1 without one: the selection runs from it to the
	// cursor.
	anchor     int
	offset     int
	removed    int
	excluded   int
	freed      int64
	sortBy     column
	descending bool
	// confirm asks for a "y" before a deletion.
	confirm bool
}

// Handle acts on a key, calling redraw before a slow action so that the screen says what runs. It reports whether
// the list should close. The editor, a question or a page in front of the list takes the key first.
func (b *browser) Handle(ctx context.Context, key string, rows int, redraw func()) bool {
	switch {
	case b.pending != nil:
		pending := b.pending
		b.pending = nil
		// The selection stays shown while the question waits; the answer ends it.
		b.anchor = -1

		if key != "y" && key != "Y" {
			b.status = "cancelled"

			return false
		}

		b.perform(ctx, pending, redraw)
	case b.editor != nil:
		if b.editor.Handle(ctx, key, rows, redraw) {
			b.editor = nil
		}
	case b.page != nil:
		return b.handlePage(key, rows)
	default:
		return b.command(ctx, key, rows, redraw)
	}

	return false
}

// View draws the screen, rows lines of at most columns characters.
func (b *browser) View(rows, columns int) []string {
	switch {
	case b.editor != nil:
		return b.editor.View(rows, columns)
	case b.page != nil:
		return b.pageView(rows, columns)
	default:
		return b.listView(rows, columns)
	}
}

// command acts on a key of the list itself, and reports whether the list should close.
func (b *browser) command(ctx context.Context, key string, rows int, redraw func()) bool {
	if move, shifted := unshifted(key); shifted {
		b.extend(move, rows)

		return false
	}

	// Any other key than d ends a selection, as if Shift were released: d deletes it first.
	if key != "d" && key != tui.KeyDelete {
		b.unselect()
	}

	switch key {
	case "q", tui.KeyEscape, tui.KeyInterrupt:
		return true
	case "?", "h", tui.KeyHelp:
		b.showHelp()
	case tui.KeyEnter:
		b.edit()
	case "d", tui.KeyDelete:
		b.removeSelected(ctx, redraw)
	case "c":
		b.switchQuestion()
	case "x":
		b.exclude(ctx, false)
	case "X":
		b.exclude(ctx, true)
	case "p":
		b.showPackages(ctx, redraw)
	default:
		b.sortOrMove(key, rows)
	}

	return false
}

// sortOrMove sorts the list by the column of key, or moves the cursor.
func (b *browser) sortOrMove(key string, rows int) {
	switch key {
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
}

// listView draws the lost paths, a page of them around the cursor.
func (b *browser) listView(rows, columns int) []string {
	listRows := pageRows(rows)

	b.offset = tui.Follow(b.cursor, b.offset, listRows, len(b.items))

	header := fmt.Sprintf("glus lostfiles  %d lost paths  %s", len(b.items), cli.Human(bytesIn(b.items)))
	if b.removed > 0 || b.excluded > 0 {
		header += fmt.Sprintf("  deleted %d (%s)  excluded %d", b.removed, cli.Human(b.freed), b.excluded)
	}

	// The root goes last: a long one is what the width of the terminal cuts, not the counts.
	header += "  root " + b.root

	lines := []string{tui.Header(header, columns), tui.Fit(b.columnNames(), columns)}
	first, last := b.selection()

	for row := range listRows {
		index := b.offset + row

		switch {
		case index >= len(b.items):
			lines = append(lines, "")
		// The selected paths show as the cursor does; without a selection, that is the cursor alone.
		case index >= first && index <= last:
			lines = append(lines, tui.Highlight(lineColor(b.items[index].event), b.line(b.items[index]), columns))
		default:
			// The colour goes around the fitted text, so that it neither counts in the width nor gets cut.
			text := tui.Fit(b.line(b.items[index]), columns)
			if color := lineColor(b.items[index].event); color != "" {
				text = color + text + tui.Plain
			}

			lines = append(lines, text)
		}
	}

	if len(b.items) == 0 && b.status == "" {
		b.status = "no lost paths left"
	}

	help := keyHelp
	if !b.confirm {
		help = keyHelpAtOnce
	}

	return append(lines, tui.Fit(b.status, columns), tui.Fit(help, columns))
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
	b.cursor, _ = tui.Move(key, b.cursor, len(b.items), pageRows(rows))
}

// pageRows is the number of lines of a list on a screen of rows lines.
func pageRows(rows int) int {
	return max(rows-headerLines-footerLines, 1)
}

// showPackages lists the packages that use the selected directory, or the directory that holds the selected path:
// those whose files keep a lost file company tell where it may come from, and none uses a lost directory. Every
// CONTENTS is read, so the screen says so first.
func (b *browser) showPackages(ctx context.Context, redraw func()) {
	current := b.selected()
	if current == nil {
		return
	}

	dir := current.event.Path
	if current.event.Type != lostfiles.TypeDir {
		dir = path.Dir(dir)
	}

	b.status = "working: packages that use " + dirName(dir)

	redraw()

	names, err := b.actions.packages(ctx, dir)

	switch {
	case err != nil:
		b.status = "packages not read: " + cli.Quote(err.Error())
	case len(names) == 0:
		b.status = "no package uses " + dirName(dir)
	default:
		header := "glus lostfiles  " + cli.Plural(len(names), "package uses", "packages use") + " " + dirName(dir)

		b.status = ""
		b.page = &page{
			header: header, head: "package", help: packagesHelp, back: []string{"p"}, lines: names, offset: 0,
		}
	}
}

// handlePage acts on a key while a page is shown: it scrolls it, or goes back to the lost paths.
func (b *browser) handlePage(key string, rows int) bool {
	switch {
	case key == tui.KeyInterrupt:
		return true
	case key == "q" || key == tui.KeyEscape || slices.Contains(b.page.back, key):
		b.page = nil
	default:
		b.page.offset, _ = tui.Move(key, b.page.offset, len(b.page.lines), pageRows(rows))
	}

	return false
}

// pageView draws a page, its lines from the offset.
func (b *browser) pageView(rows, columns int) []string {
	shown := b.page
	count := pageRows(rows)
	shown.offset = max(min(shown.offset, len(shown.lines)-count), 0)

	lines := []string{tui.Header(shown.header, columns), tui.Fit(shown.head, columns)}

	for row := range count {
		line := ""
		if index := shown.offset + row; index < len(shown.lines) {
			line = tui.Fit(shown.lines[index], columns)
		}

		lines = append(lines, line)
	}

	place := fmt.Sprintf("%d-%d of %d", shown.offset+1, min(shown.offset+count, len(shown.lines)), len(shown.lines))

	return append(lines, tui.Fit(place, columns), tui.Fit(shown.help, columns))
}

// showHelp shows the keys of the list and of the editor.
func (b *browser) showHelp() {
	keys := [][2]string{
		{"↑ ↓ k j", "move one line"},
		{"PgUp PgDn", "move one page"},
		{"Home End g G", "go to the first or the last path"},
		{"Enter", "edit the file, when it is text"},
		{"d Delete", "delete the path and all below it; after a y, unless c stopped it"},
		{"Shift ↑ ↓", "select the paths the cursor passes; also with PgUp PgDn Home End"},
		{"", "d deletes the selected paths, and another key unselects them"},
		{"c", "ask before each deletion, or stop asking, until the list closes"},
		{"x", "exclude the path in " + b.settings},
		{"X", "exclude the directory that holds the path, after a y"},
		{"p", "list the packages that use the directory of the path"},
		{"n", "sort by path; again, in reverse"},
		{"s", "sort by size, the largest first; again, the smallest first"},
		{"t", "sort by date, the newest first; again, the oldest first"},
		{"o", "sort by owner and group; again, in reverse"},
		{"? h F1", "show these keys"},
		{"q Esc Ctrl-C", "leave the list"},
		{"", ""},
		{"In the editor:", ""},
		{"↑ ↓ ← →", "move one line or character"},
		{"PgUp PgDn", "move one page"},
		{"Home End", "go to the start or the end of the line"},
		{"Ctrl-S", "save"},
		{"Esc Ctrl-C", "leave the editor, asking first about changes not saved"},
	}

	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, strings.TrimRight(fmt.Sprintf("%-*s %s", keyWidth, key[0], key[1]), " "))
	}

	b.page = &page{
		header: "glus lostfiles  keys", head: fmt.Sprintf("%-*s %s", keyWidth, "key", "action"), help: helpPageHelp,
		back: []string{"?", "h", tui.KeyHelp}, lines: lines, offset: 0,
	}
}

// switchQuestion turns the question before a deletion on or off, for the rest of the run.
func (b *browser) switchQuestion() {
	b.confirm = !b.confirm

	b.status = "d deletes at once, without asking"
	if b.confirm {
		b.status = "d asks for a y before each deletion"
	}
}

// edit opens the selected file in the editor, when it is text: valid UTF-8 without NUL bytes, of at most
// maxEditBytes. A save goes through the actions, and the list takes the saved file for the one the scan saw, so
// that a deletion after it is not refused as a change.
func (b *browser) edit() {
	current := b.selected()
	if current == nil {
		return
	}

	event, name := current.event, displayName(current.event)

	switch {
	case event.Type != lostfiles.TypeFile:
		b.status = "not a file to edit: " + name + " (" + event.Type.String() + ")"

		return
	case event.Info.Size() > maxEditBytes:
		b.status = "too large to edit: " + name + " holds " + cli.Human(event.Info.Size()) + ", over " +
			cli.Human(maxEditBytes)

		return
	}

	content, err := b.actions.read(event)

	switch {
	case err != nil:
		b.status = "not read: " + cli.Quote(err.Error())

		return
	case !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0:
		b.status = "not a text file: " + name

		return
	}

	save := func(text string) error {
		info, err := b.actions.write(event, []byte(text))
		if err != nil {
			return err
		}

		event.Info = info
		b.status = "saved " + name

		index := slices.IndexFunc(b.items, func(entry item) bool { return entry.event.Path == event.Path })
		if index >= 0 {
			b.items[index].event = event
		}

		return nil
	}

	b.status = ""
	b.editor = tui.NewEditor("glus lostfiles  edit", name, string(content), save)
}

// dirName writes a directory as the list does, with a trailing "/".
func dirName(dir string) string {
	return cli.Quote(strings.TrimSuffix(dir, "/") + "/")
}

// selected is the item under the cursor, or nil when the list is empty.
func (b *browser) selected() *item {
	if len(b.items) == 0 {
		return nil
	}

	return &b.items[b.cursor]
}

// removeSelected deletes the selected path, after a "y" when the list confirms deletions.
func (b *browser) removeSelected(ctx context.Context, redraw func()) {
	current := b.selected()
	if current == nil {
		return
	}

	first, last := b.selection()
	if last > first {
		b.removeMany(ctx, first, last, redraw)

		return
	}

	event := current.event
	what := describeRemoval(event)

	removal := &question{
		text: "delete " + displayName(event) + " (" + what + ")",
		run: func(ctx context.Context, _ func()) string {
			unused, err := b.actions.remove(ctx, event)
			if errors.Is(err, errLinkGone) {
				b.drop(event.Path)

				return errLinkGone.Error() + ": " + displayName(event)
			}

			if err != nil {
				b.showDeletions("not deleted: "+displayName(event), []error{err}, nil)

				return "not deleted: " + cli.Quote(err.Error())
			}

			b.removed++
			b.freed += bytesOf(event)
			b.drop(event.Path)

			if len(unused) == 0 {
				return "deleted " + displayName(event)
			}

			status := "deleted " + displayName(event) + ", " + namedByIdle
			b.showDeletions(status, nil, []idleNames{{path: event.Path, unused: unused}})

			return status
		},
	}

	b.remove(ctx, removal, "Delete "+displayName(event)+" ("+what+")?", redraw)
}

// removeMany deletes the selected paths from first to last, one after the other: each is checked as a deletion of
// one path, and a refused one stays on the list.
func (b *browser) removeMany(ctx context.Context, first, last int, redraw func()) {
	items := slices.Clone(b.items[first : last+1])
	amount := cli.Human(bytesIn(items))
	what := countPaths(len(items)) + ", " + amount + " in all"

	removal := &question{
		text: "delete " + what,
		run: func(ctx context.Context, redraw func()) string {
			deleted, gone, refused, idle := b.removeEach(ctx, items, redraw)
			// The path after the deleted ones takes the place of the first.
			b.cursor = max(min(first, len(b.items)-1), 0)

			switch {
			case len(refused) > 0:
				b.showDeletions(fmt.Sprintf("%d of %d paths not deleted", len(refused), len(items)), refused, idle)
			case len(idle) > 0:
				b.showDeletions("deleted "+countPaths(deleted)+", some "+namedByIdle, nil, idle)
			}

			return deletedSummary(deleted, gone, len(items), refused)
		},
	}

	b.remove(
		ctx,
		removal,
		"Delete the "+strconv.Itoa(len(items))+" selected paths, "+amount+" in all?",
		redraw,
	)
}

// selectedLinks tells, by their indices, which links of items lead to each other one or, for a directory, to a path
// below it: with one of them left, its deletion would be refused as in use.
func selectedLinks(items []item) map[int][]int {
	selected := make(map[string]int, len(items))
	for index, entry := range items {
		selected[entry.event.Path] = index
	}

	links := map[int][]int{}

	for index, entry := range items {
		if entry.target == "" {
			continue
		}

		for name := range fsroot.Up(entry.target) {
			if dest, found := selected[name]; found {
				links[dest] = append(links[dest], index)
			}
		}
	}

	return links
}

// A selected service link can keep another selected path in use. Visit the link first even when it points
// to another link. The scan only determines the order: each deletion still checks the live tree.
func removalOrder(items []item) []item {
	links := selectedLinks(items)
	if len(links) == 0 {
		return items
	}

	ordered := make([]item, 0, len(items))
	seen := make([]bool, len(items))

	var visit func(int)

	visit = func(index int) {
		if seen[index] {
			return
		}

		// A loop of broken links must never schedule a second attempt.
		seen[index] = true
		for _, link := range links[index] {
			visit(link)
		}

		ordered = append(ordered, items[index])
	}
	for index := range items {
		visit(index)
	}

	return ordered
}

// removeEach reports how many entries it deleted, those that went with a directory above them included, how many links
// had already gone, why it did not delete the others, and what names the deleted ones in services that do not run. It
// stops when ctx ends.
func (b *browser) removeEach(ctx context.Context, items []item, redraw func()) (int, int, []error,
	[]idleNames,
) {
	var (
		deleted, gone int
		refused       []error
		idle          []idleNames
	)

	removed := map[string]bool{}

	for index, entry := range removalOrder(items) {
		event := entry.event

		if ctx.Err() != nil {
			break
		}

		b.status = fmt.Sprintf("working: delete %d of %d, %s", index+1, len(items), displayName(event))

		redraw()

		var (
			unused []string
			err    error
		)

		// --expand lists what a directory holds beside it.
		if !within(event.Path, removed) {
			unused, err = b.actions.remove(ctx, event)
		}

		switch {
		case errors.Is(err, errLinkGone):
			gone++
		case err != nil:
			refused = append(refused, err)

			continue
		default:
			deleted++
			b.removed++
			b.freed += bytesOf(event)
			removed[event.Path] = true
		}

		if len(unused) > 0 {
			idle = append(idle, idleNames{path: event.Path, unused: unused})
		}

		b.drop(event.Path)
	}

	return deleted, gone, refused, idle
}

// within tells whether name is one of dirs or a path below one.
func within(name string, dirs map[string]bool) bool {
	for dir := range fsroot.Up(name) {
		if dirs[dir] {
			return true
		}
	}

	return false
}

// deletedSummary tells how many of count paths were deleted, and why the first refused one was not.
func deletedSummary(deleted, gone, count int, refused []error) string {
	if deleted == count {
		return "deleted " + countPaths(count)
	}

	text := fmt.Sprintf("deleted %d of %d paths", deleted, count)
	if gone > 0 {
		text += ", " + cli.Plural(gone, "link", "links") + " already absent"
	}

	switch len(refused) {
	case 0:
	case 1:
		text += "; not deleted: " + cli.Quote(refused[0].Error())
	default:
		text += fmt.Sprintf("; not deleted: %s (and %d more)", cli.Quote(refused[0].Error()), len(refused)-1)
	}

	return text
}

// showDeletions lists under header why the deletions of refused did not happen, a line for each and for a path in
// use one for each of its uses, which the status line has no room for; and then what names each deleted path of
// idle in services that do not run, which starting them again would miss.
func (b *browser) showDeletions(header string, refused []error, idle []idleNames) {
	var lines []string

	for _, err := range refused {
		used, isUsed := errors.AsType[*lostfiles.UseError](err)
		if !isUsed {
			lines = append(lines, cli.Quote(err.Error()))

			continue
		}

		lines = append(lines, cli.Quote(used.Path)+": "+lostfiles.ErrInUse.Error()+":")
		for _, reason := range used.Reasons {
			lines = append(lines, "  "+cli.Quote(reason))
		}
	}

	for _, deleted := range idle {
		lines = append(lines, cli.Quote(deleted.path)+": deleted, "+namedByIdle+":")
		for _, reason := range deleted.unused {
			lines = append(lines, "  "+cli.Quote(reason))
		}
	}

	b.page = &page{
		header: "glus lostfiles  " + header, head: "why", help: refusedHelp, back: nil, lines: lines, offset: 0,
	}
}

// remove runs a deletion at once when the list does not ask, or asks prompt and waits for a "y".
func (b *browser) remove(ctx context.Context, removal *question, prompt string, redraw func()) {
	if !b.confirm {
		b.anchor = -1
		b.perform(ctx, removal, redraw)

		return
	}

	b.pending = removal
	b.status = tui.Bold + prompt + " y/N" + tui.Plain
}

// extend moves the cursor by move, a key without Shift, and selects the paths from where the selection started to
// the cursor.
func (b *browser) extend(move string, rows int) {
	if len(b.items) == 0 {
		return
	}

	if b.anchor < 0 {
		b.anchor = b.cursor
	}

	b.move(move, rows)

	first, last := b.selection()

	b.status = countPaths(last-first+1) + " selected, " + cli.Human(bytesIn(b.items[first:last+1])) +
		": d deletes them, another key unselects them"
}

// unselect ends a selection, and the status line that counts it.
func (b *browser) unselect() {
	if b.anchor >= 0 {
		b.anchor = -1
		b.status = ""
	}
}

// selection is the first and the last index of the selected paths; without a selection, the cursor's.
func (b *browser) selection() (int, int) {
	if b.anchor < 0 {
		return b.cursor, b.cursor
	}

	return min(b.anchor, b.cursor), max(b.anchor, b.cursor)
}

// unshifted is the move of a key with Shift, which selects the paths that the cursor passes.
func unshifted(key string) (string, bool) {
	switch key {
	case tui.KeyShiftUp:
		return tui.KeyUp, true
	case tui.KeyShiftDown:
		return tui.KeyDown, true
	case tui.KeyShiftPageUp:
		return tui.KeyPageUp, true
	case tui.KeyShiftPageDown:
		return tui.KeyPageDown, true
	case tui.KeyShiftHome:
		return tui.KeyHome, true
	case tui.KeyShiftEnd:
		return tui.KeyEnd, true
	default:
		return "", false
	}
}

// countPaths is "1 path" or "N paths".
func countPaths(count int) string {
	return cli.Plural(count, "path", "paths")
}

// perform runs the action of a question, after redrawing the screen to tell that it runs.
func (b *browser) perform(ctx context.Context, action *question, redraw func()) {
	b.status = "working: " + action.text

	redraw()

	b.status = action.run(ctx, redraw)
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
	} else if what := staysReported(current.event); what != "" {
		b.status = "not excluded: a scan reports " + what + " even where a rule hides it"

		return
	}

	pattern := literalPattern(name)
	if isDir {
		pattern = strings.TrimSuffix(pattern, "/") + "/"
	}

	run := func(context.Context, func()) string {
		added, err := b.actions.exclude(pattern)

		switch {
		case err != nil:
			return "not excluded: " + err.Error()
		case added:
			b.excluded++
		}

		b.dropIf(func(event lostfiles.Event) bool { return hides(name, event) })

		return "excluded " + cli.Quote(pattern) + " in " + b.settings
	}

	if !directory {
		b.status = run(ctx, nil)

		return
	}

	b.pending = &question{text: "exclude " + cli.Quote(pattern), run: run}
	b.status = tui.Bold + "Exclude " + cli.Quote(
		pattern,
	) + " and everything below it in " + b.settings + "? y/N" + tui.Plain
}

// staysReported names what event is when a scan reports it even where a rule or an exclusion hides it: a broken
// link, or the directory of an interrupted merge. It is empty for any other path.
func staysReported(event lostfiles.Event) string {
	switch {
	case event.Type == lostfiles.TypeBroken:
		return "a broken link"
	case slices.Contains(event.Hints, lostfiles.HintInterruptedMerge):
		return "the directory of an interrupted merge"
	default:
		return ""
	}
}

// hides tells whether an exclusion of name keeps a scan from reporting event: not the directory of an interrupted
// merge, nor a broken link below the directories where a scan looks for them all the same.
func hides(name string, event lostfiles.Event) bool {
	return fsroot.Within(event.Path, name) &&
		(staysReported(event) == "" || event.Type == lostfiles.TypeBroken && !lostfiles.SearchesLinks(name))
}

// drop takes name and everything below it off the list.
func (b *browser) drop(name string) {
	b.dropIf(func(event lostfiles.Event) bool { return fsroot.Within(event.Path, name) })
}

// dropIf takes the paths that gone tells off the list.
func (b *browser) dropIf(gone func(lostfiles.Event) bool) {
	b.items = slices.DeleteFunc(b.items, func(entry item) bool { return gone(entry.event) })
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
		label(bySize), len(cli.DateForm), label(byDate), ageWidth, "age", label(byPath))
}

// line is one lost path: permissions, owner, size, date, age and the path, as ls -l shows them.
func (b *browser) line(entry item) string {
	event := entry.event
	size := "-"

	if taken, known := event.Size(); known {
		size = cli.Human(taken)
	}

	modified := modifiedOf(event)
	text := fmt.Sprintf(
		"%s %-*s %*s %s %*s %s",
		tui.LsMode(event.Info.Mode()),
		ownerWidth,
		tui.Fit(entry.owner, ownerWidth),
		sizeWidth,
		size,
		modified.Format(cli.DateForm),
		ageWidth,
		age(b.now.Sub(modified)),
		displayName(event),
	)

	if event.Target != "" {
		text += " -> " + cli.Quote(event.Target)
	}

	// The mode of every link reads lrwxrwxrwx: the note tells a broken one where its colour does not show.
	notes := event.Hints
	if event.Type == lostfiles.TypeBroken {
		notes = slices.Concat([]string{event.Type.String()}, notes)
	}

	if len(notes) > 0 {
		text += commentMark + strings.Join(notes, ", ")
	}

	return text
}

// lineColor is the colour of the line of a lost path that needs a look, or "": red for a broken link, and yellow for
// what deleting would not settle or would harm: a pending configuration update, which etc-update merges, a path that
// a process holds open, and one whose owner the tree does not define. Its note after "#" says the same in words.
func lineColor(event lostfiles.Event) string {
	switch {
	case event.Type == lostfiles.TypeBroken:
		return tui.Red
	case slices.ContainsFunc(event.Hints, func(hint string) bool {
		return hint == lostfiles.HintConfigPending || hint == lostfiles.HintInUse || hint == lostfiles.HintUnknownOwner
	}):
		return tui.Yellow
	default:
		return ""
	}
}

// describeRemoval tells what a deletion removes.
func describeRemoval(event lostfiles.Event) string {
	text := event.Type.String()

	if event.Dir != nil {
		text += ", " + cli.Plural(event.Dir.Entries, "entry", "entries")
	}

	if taken, known := event.Size(); known {
		text += ", " + cli.Human(taken)
	}

	if len(event.OpenBy) > 0 {
		text += ", held open by " + cli.Plural(len(event.OpenBy), "process", "processes")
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
	taken, _ := event.Size()

	return taken
}

// bytesIn is how many bytes the paths of items take.
func bytesIn(items []item) int64 {
	var total int64
	for _, entry := range items {
		total += bytesOf(entry.event)
	}

	return total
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
